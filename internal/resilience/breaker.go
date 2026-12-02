package resilience

import (
	"sync"
	"time"
)

// State 表示熔断器当前状态。
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

// BreakerConfig 配置熔断器阈值与冷却退避。
type BreakerConfig struct {
	Name             string
	FailureThreshold int           // 连续失败多少次熔断，默认 3
	Cooldown         time.Duration // 首次熔断冷却时长，默认 30s
	MaxCooldown      time.Duration // 连续半开探测失败时的最大冷却时长，默认 5m
	Now              func() time.Time
}

// BreakerSnapshot 是熔断器状态的只读快照，适合健康检查与排障展示。
type BreakerSnapshot struct {
	Name              string `json:"name,omitempty"`
	State             State  `json:"state"`
	ConsecutiveFails  int    `json:"consecutiveFails"`
	OpenTrips         int    `json:"openTrips"`
	CooldownRemaining int64  `json:"cooldownRemainingSec"`
	LastFailure       string `json:"lastFailure,omitempty"`
	LastStateChangeAt int64  `json:"lastStateChangeAt,omitempty"`
}

// CircuitBreaker 实现三态熔断器（Closed → Open → HalfOpen）。
//
// HalfOpen 阶段只放行一个探测请求，避免并发惊群打挂正在恢复的下游服务；
// 若探测再次失败，冷却时间按指数退避延长，直到探测成功后重置。
type CircuitBreaker struct {
	name      string
	threshold int
	backoff   *Backoff
	now       func() time.Time

	mu           sync.Mutex
	state        State
	failures     int
	openTrips    int
	openedUntil  time.Time
	probeInUse   bool
	lastFailure  string
	lastChangeAt time.Time
}

// NewCircuitBreaker 创建熔断器实例。
func NewCircuitBreaker(cfg BreakerConfig) *CircuitBreaker {
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = 3
	}
	cooldown := cfg.Cooldown
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	maxCooldown := cfg.MaxCooldown
	if maxCooldown < cooldown {
		maxCooldown = max(5*time.Minute, cooldown)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &CircuitBreaker{
		name:         cfg.Name,
		threshold:    threshold,
		backoff:      NewBackoff(cooldown, maxCooldown, 2),
		now:          nowFn,
		state:        StateClosed,
		lastChangeAt: nowFn(),
	}
}

// Allow 判断本次请求是否允许穿透到下游。
//
// 返回 false 时调用方应直接走保底通道；返回 true 且处于 HalfOpen 时，
// 调用方必须在请求结束后调用 RecordSuccess 或 RecordFailure 释放探测名额。
func (b *CircuitBreaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case StateClosed:
		return true
	case StateOpen:
		now := b.now()
		if now.Before(b.openedUntil) {
			return false
		}
		b.state = StateHalfOpen
		b.probeInUse = true
		b.lastChangeAt = now
		return true
	case StateHalfOpen:
		if b.probeInUse {
			return false
		}
		b.probeInUse = true
		return true
	default:
		return true
	}
}

// RecordSuccess 记录一次成功，关闭熔断并清零退避计数。
func (b *CircuitBreaker) RecordSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()

	changed := b.state != StateClosed
	b.state = StateClosed
	b.failures = 0
	b.openTrips = 0
	b.probeInUse = false
	b.openedUntil = time.Time{}
	b.lastFailure = ""
	b.backoff.Reset()
	if changed {
		b.lastChangeAt = b.now()
	}
}

// RecordFailure 记录一次失败；达到阈值或半开探测失败时立即打开熔断。
func (b *CircuitBreaker) RecordFailure(reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.now()
	b.failures++
	b.lastFailure = reason

	if b.state == StateHalfOpen || b.failures >= b.threshold {
		b.probeInUse = false
		b.openTrips++
		b.state = StateOpen
		b.openedUntil = now.Add(b.backoff.Next())
		b.lastChangeAt = now
	}
}

// TripOpen 直接把熔断器置为 Open 状态（用于启动探活失败，避免首个请求长时间阻塞）。
func (b *CircuitBreaker) TripOpen(reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.now()
	b.state = StateOpen
	b.probeInUse = false
	b.openTrips++
	b.lastFailure = reason
	b.openedUntil = now.Add(b.backoff.Next())
	b.lastChangeAt = now
}

// Reset 手动恢复熔断器到 Closed 状态。
func (b *CircuitBreaker) Reset() {
	b.RecordSuccess()
}

// IsOpen 报告当前是否处于熔断拒绝期（冷却未结束）。
func (b *CircuitBreaker) IsOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state == StateOpen && b.now().Before(b.openedUntil)
}

// Snapshot 返回只读状态快照。
func (b *CircuitBreaker) Snapshot() BreakerSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.now()
	state := b.state
	remain := int64(0)
	if state == StateOpen {
		if d := b.openedUntil.Sub(now); d > 0 {
			remain = int64((d + time.Second - 1) / time.Second)
		} else {
			state = StateHalfOpen
		}
	}
	return BreakerSnapshot{
		Name:              b.name,
		State:             state,
		ConsecutiveFails:  b.failures,
		OpenTrips:         b.openTrips,
		CooldownRemaining: remain,
		LastFailure:       b.lastFailure,
		LastStateChangeAt: b.lastChangeAt.UnixMilli(),
	}
}
