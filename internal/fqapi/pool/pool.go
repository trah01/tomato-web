package pool

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MinSize 是设备池最小槽位数。
	MinSize = 1
	// DefaultSize 是设备池默认槽位数。
	DefaultSize = 5
	// MaxSize 是设备池允许的最大槽位数。
	MaxSize = 20

	failureThreshold  = 2
	refillCooldown    = 2 * time.Hour
	autoResetDelay    = 2 * time.Minute
	autoResetThrottle = 30 * time.Minute
	maintenancePeriod = 2 * time.Minute
)

var staggerIntervals = []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second}

// ErrExhausted 表示设备池里已经没有可用设备。
var ErrExhausted = errors.New("fqapi: 设备池已耗尽")

// ProvisionFunc 注册一台新设备（可附带权益激活）。
type ProvisionFunc func(ctx context.Context) (*PoolSlot, error)

// ActivateFunc 为指定设备申请内容密钥并同步客户端当前设备。
type ActivateFunc func(ctx context.Context, st *DeviceState) (contentKey string, err error)

// Options 配置设备池行为。
type Options struct {
	Path      string
	Size      int
	Strategy  Strategy
	Provision ProvisionFunc
	Activate  ActivateFunc
	Logger    func(format string, args ...any)
	Now       func() time.Time
}

// DevicePool 管理多台匿名设备的轮询调度、健康状态、异常切换与自动补员。
type DevicePool struct {
	path     string
	size     int
	strategy Strategy
	logf     func(format string, args ...any)
	now      func() time.Time

	provision  ProvisionFunc
	activateFn ActivateFunc
	onSwitch   func(st *DeviceState)

	mu         sync.Mutex
	logMu      sync.RWMutex
	opMu       sync.Mutex
	activateMu sync.Mutex

	activating atomic.Bool
	state      PoolState
	unverified bool
	rrCursor   int

	bgMu     sync.Mutex
	bgParent context.Context
	bgCtx    context.Context
	bgCancel context.CancelFunc
	resetOn  bool
}

// New 创建设备池。
func New(opt Options) *DevicePool {
	size := opt.Size
	if size <= 0 {
		size = DefaultSize
	}
	if size > MaxSize {
		size = MaxSize
	}
	nowFn := opt.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	strategy := opt.Strategy
	if strategy == "" {
		strategy = StrategyRoundRobin
	}
	return &DevicePool{
		path:       opt.Path,
		size:       size,
		strategy:   strategy,
		logf:       opt.Logger,
		now:        nowFn,
		provision:  opt.Provision,
		activateFn: opt.Activate,
	}
}

// SetLogger 设置日志输出。
func (p *DevicePool) SetLogger(fn func(format string, args ...any)) {
	p.logMu.Lock()
	p.logf = fn
	p.logMu.Unlock()
}

// SetOnSwitch 注册「故障/手动切换设备成功」回调（用于同步 unidbg 签名服务）。
func (p *DevicePool) SetOnSwitch(fn func(st *DeviceState)) {
	p.mu.Lock()
	p.onSwitch = fn
	p.mu.Unlock()
}

// Strategy 返回当前设备选取策略。
func (p *DevicePool) Strategy() Strategy {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.strategy
}

// Size 返回槽位容量。
func (p *DevicePool) Size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.size
}

// ActivatingNow 报告是否正在执行设备激活（防止重入死锁）。
func (p *DevicePool) ActivatingNow() bool { return p.activating.Load() }

func (p *DevicePool) log(format string, args ...any) {
	p.logMu.RLock()
	fn := p.logf
	p.logMu.RUnlock()
	if fn != nil {
		fn(format, args...)
	}
}

func (p *DevicePool) notifySwitch(st *DeviceState) {
	p.mu.Lock()
	fn := p.onSwitch
	p.mu.Unlock()
	if fn == nil || st == nil {
		return
	}
	cp := *st
	fn(&cp)
}

// Ensure 保证池子里有一台可用设备并已申请内容密钥。
func (p *DevicePool) Ensure(ctx context.Context) error {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	if sess, err := p.activateFirstHealthy(ctx, p.activeIndex()); err == nil && sess != nil {
		return nil
	} else if !errors.Is(err, ErrExhausted) && p.hasAnySlots() {
		return err
	}
	return p.provisionFirstLocked(ctx)
}

// StartBackground 启动错峰补槽与定期维护协程（到期自动重置 + 过冷却 dead 槽自动补员）。
func (p *DevicePool) StartBackground(parent context.Context) {
	p.bgMu.Lock()
	if p.bgCancel != nil {
		p.bgCancel()
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	p.bgParent = parent
	p.bgCtx = ctx
	p.bgCancel = cancel
	p.bgMu.Unlock()

	p.fillWithContext(ctx)
	go p.maintenanceLoop(ctx)
}

// Fill 兼容旧接口：启动后台错峰补槽与维护任务。
func (p *DevicePool) Fill(ctx context.Context) {
	p.StartBackground(ctx)
}

// Close 停止所有后台协程。
func (p *DevicePool) Close() {
	p.bgMu.Lock()
	cancel := p.bgCancel
	p.bgCancel = nil
	p.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (p *DevicePool) fillWithContext(ctx context.Context) {
	go func() {
		const maxConsecutiveFails = 3
		fails := 0
		for step := 0; ; step++ {
			p.mu.Lock()
			cur := len(p.state.Slots)
			target := p.size
			p.mu.Unlock()
			if cur >= target {
				return
			}
			delay := staggerIntervals[len(staggerIntervals)-1]
			if step < len(staggerIntervals) {
				delay = staggerIntervals[step]
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			err := p.fillSlot(reqCtx, cur)
			cancel()
			if err != nil {
				fails++
				if ctx.Err() == nil {
					p.log("设备池: 槽 %d 注册失败（%d/%d）: %v", cur, fails, maxConsecutiveFails, err)
				}
				if fails >= maxConsecutiveFails {
					return
				}
				continue
			}
			fails = 0
			p.log("设备池: 槽 %d 已就绪（%s）", cur, p.Summary())
		}
	}()
}

func (p *DevicePool) maintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(maintenancePeriod)
	defer ticker.Stop()

	p.runMaintenanceOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.runMaintenanceOnce(ctx)
		}
	}
}

func (p *DevicePool) runMaintenanceOnce(ctx context.Context) {
	nowMs := p.now().UnixMilli()

	p.mu.Lock()
	resetDue := p.state.AutoResetAt > 0 && p.state.AutoResetAt <= nowMs
	var dueRefill []int
	for i, s := range p.state.Slots {
		if s != nil && s.Health == SlotDead && s.RefillCooldownUntil > 0 && s.RefillCooldownUntil <= nowMs {
			dueRefill = append(dueRefill, i)
		}
	}
	p.mu.Unlock()

	if resetDue {
		reqCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		err := p.Reset(reqCtx)
		cancel()
		if err != nil {
			p.log("设备池: 到期自动重置失败: %v", err)
		} else {
			p.log("设备池: 到期自动重置完成（%s）", p.Summary())
			p.fillWithContext(ctx)
		}
		return
	}

	for _, idx := range dueRefill {
		if ctx.Err() != nil {
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := p.Refill(reqCtx, idx)
		cancel()
		if err != nil {
			p.log("设备池: 槽 %d 冷却到期自动补员失败: %v", idx, err)
		} else {
			p.log("设备池: 槽 %d 冷却到期自动补员完成", idx)
		}
	}
}

func (p *DevicePool) fillSlot(ctx context.Context, index int) error {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.Lock()
	if index < len(p.state.Slots) && p.state.Slots[index] != nil && p.state.Slots[index].Device != nil {
		p.mu.Unlock()
		return nil
	}
	if len(p.state.Slots) >= p.size {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	if p.provision == nil {
		return errors.New("未配置设备注册器")
	}
	slot, err := p.provision(ctx)
	if err != nil {
		return err
	}

	p.mu.Lock()
	if len(p.state.Slots) >= p.size {
		p.mu.Unlock()
		return nil
	}
	slot.Index = len(p.state.Slots)
	p.state.Slots = append(p.state.Slots, slot)
	if p.state.ActiveIndex >= len(p.state.Slots) {
		p.state.ActiveIndex = 0
	}
	err = p.saveLocked()
	p.mu.Unlock()
	return err
}

func (p *DevicePool) provisionFirstLocked(ctx context.Context) error {
	if p.provision == nil {
		return errors.New("未配置设备注册器")
	}
	slot, err := p.provision(ctx)
	if err != nil {
		return err
	}
	slot.Index = 0

	p.mu.Lock()
	if len(p.state.Slots) == 0 {
		p.state.Slots = append(p.state.Slots, slot)
	} else {
		p.state.Slots[0] = slot
	}
	p.state.ActiveIndex = 0
	p.rrCursor = 0
	p.unverified = false
	if err := p.saveLocked(); err != nil {
		p.mu.Unlock()
		return err
	}
	p.mu.Unlock()

	p.log("设备池: 槽 0 注册完成（%s）", slotDeviceID(slot))
	_, err = p.ensureSlotSession(ctx, 0)
	return err
}

func (p *DevicePool) activeIndex() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.ActiveIndex
}

func (p *DevicePool) hasAnySlots() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.state.Slots) > 0
}

func (p *DevicePool) activeSlotLocked() *PoolSlot {
	if p.state.ActiveIndex < 0 || p.state.ActiveIndex >= len(p.state.Slots) {
		return nil
	}
	return p.state.Slots[p.state.ActiveIndex]
}

func slotDeviceID(s *PoolSlot) string {
	if s == nil || s.Device == nil {
		return ""
	}
	return s.Device.DeviceID
}

func truncateReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if len(reason) > 120 {
		return reason[:120] + "…"
	}
	return reason
}
