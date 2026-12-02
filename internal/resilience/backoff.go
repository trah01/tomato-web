package resilience

import (
	"context"
	"sync"
	"time"
)

// Backoff 提供有上限的指数退避序列，适用于风控冷却与异常重试。
type Backoff struct {
	mu      sync.Mutex
	initial time.Duration
	max     time.Duration
	factor  float64
	step    int
}

// NewBackoff 创建指数退避器。
func NewBackoff(initial, maxDur time.Duration, factor float64) *Backoff {
	if initial <= 0 {
		initial = time.Second
	}
	if maxDur < initial {
		maxDur = initial
	}
	if factor < 1 {
		factor = 2
	}
	return &Backoff{
		initial: initial,
		max:     maxDur,
		factor:  factor,
	}
}

// Next 返回当前退避时长并推进到下一档。
func (b *Backoff) Next() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()

	d := b.durationForStep(b.step)
	b.step++
	return d
}

// Peek 查看当前档位的退避时长（不推进）。
func (b *Backoff) Peek() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.durationForStep(b.step)
}

// Step 返回已连续退避的次数。
func (b *Backoff) Step() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.step
}

// Reset 重置退避进度到初始档位。
func (b *Backoff) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.step = 0
}

func (b *Backoff) durationForStep(step int) time.Duration {
	cur := float64(b.initial)
	for i := 0; i < step; i++ {
		cur *= b.factor
		if cur >= float64(b.max) {
			return b.max
		}
	}
	d := time.Duration(cur)
	if d > b.max {
		return b.max
	}
	return d
}

// SleepContext 按上下文等待指定时长；ctx 取消时立即返回 ctx.Err()。
func SleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
