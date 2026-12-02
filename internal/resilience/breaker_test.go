package resilience

import (
	"context"
	"testing"
	"time"
)

func TestCircuitBreakerTransitions(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cb := NewCircuitBreaker(BreakerConfig{
		Name:             "test",
		FailureThreshold: 2,
		Cooldown:         10 * time.Second,
		MaxCooldown:      40 * time.Second,
		Now:              func() time.Time { return now },
	})

	if !cb.Allow() {
		t.Fatal("Closed 状态应允许请求")
	}
	cb.RecordFailure("err-1")
	if cb.IsOpen() || !cb.Allow() {
		t.Fatal("未达到阈值前不应熔断")
	}

	cb.RecordFailure("err-2")
	if !cb.IsOpen() || cb.Allow() {
		t.Fatal("达到阈值后应进入 Open 并拒绝请求")
	}
	snap := cb.Snapshot()
	if snap.State != StateOpen || snap.CooldownRemaining != 10 {
		t.Fatalf("快照异常: %+v", snap)
	}

	// 推进 10s 进入 HalfOpen，只允许一个探测请求通过
	now = now.Add(10 * time.Second)
	if !cb.Allow() {
		t.Fatal("冷却结束后应允许首个 HalfOpen 探测")
	}
	if cb.Allow() {
		t.Fatal("HalfOpen 探测进行中应拒绝并发探测")
	}

	// 探测失败：重新 Open，且退避加倍到 20s
	cb.RecordFailure("probe-failed")
	if cb.Allow() {
		t.Fatal("探测失败后应立即回到 Open")
	}
	if snap := cb.Snapshot(); snap.CooldownRemaining != 20 {
		t.Fatalf("退避时长 = %ds, 期望 20s", snap.CooldownRemaining)
	}

	// 推进 20s 后探测成功：恢复 Closed 并重置退避
	now = now.Add(20 * time.Second)
	if !cb.Allow() {
		t.Fatal("第二次冷却后应允许探测")
	}
	cb.RecordSuccess()
	snap = cb.Snapshot()
	if snap.State != StateClosed || snap.ConsecutiveFails != 0 || snap.OpenTrips != 0 {
		t.Fatalf("成功后未重置: %+v", snap)
	}
}

func TestCircuitBreakerTripOpen(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cb := NewCircuitBreaker(BreakerConfig{
		Cooldown: 15 * time.Second,
		Now:      func() time.Time { return now },
	})
	cb.TripOpen("startup unavailable")
	if !cb.IsOpen() || cb.Allow() {
		t.Fatal("TripOpen 后应立即熔断")
	}
	now = now.Add(15 * time.Second)
	if !cb.Allow() {
		t.Fatal("冷却结束后应允许探测恢复")
	}
}

func TestBackoffSequenceAndCap(t *testing.T) {
	b := NewBackoff(30*time.Second, 2*time.Minute, 2)
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute}
	for i, w := range want {
		if got := b.Next(); got != w {
			t.Fatalf("step %d: got %s, want %s", i, got, w)
		}
	}
	b.Reset()
	if got := b.Next(); got != 30*time.Second {
		t.Fatalf("Reset 后首档 = %s, 期望 30s", got)
	}
}

func TestSleepContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := SleepContext(ctx, time.Minute); err == nil {
		t.Fatal("已取消的 context 应立即返回错误")
	}
}
