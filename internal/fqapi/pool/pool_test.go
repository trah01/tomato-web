package pool

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func newTestPool(t *testing.T, size int, strategy Strategy) (*DevicePool, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var provSeq, actSeq atomic.Int32

	p := New(Options{
		Path:     filepath.Join(t.TempDir(), "pool.json"),
		Size:     size,
		Strategy: strategy,
		Logger:   t.Logf,
		Provision: func(ctx context.Context) (*PoolSlot, error) {
			n := provSeq.Add(1)
			dev := &DeviceState{
				DeviceID:  fmt.Sprintf("%016d", 1000000+int(n)),
				InstallID: fmt.Sprintf("%016d", 2000000+int(n)),
				Model:     "Pixel 4 XL",
			}
			return &PoolSlot{
				Device:       dev,
				DeviceType:   dev.Model,
				Health:       SlotHealthy,
				RegisteredAt: time.Now().UnixMilli(),
			}, nil
		},
		Activate: func(ctx context.Context, st *DeviceState) (string, error) {
			n := actSeq.Add(1)
			return fmt.Sprintf("KEY_%s_%d", st.DeviceID, n), nil
		},
	})
	return p, &provSeq, &actSeq
}

func mustFill(t *testing.T, p *DevicePool) {
	t.Helper()
	ctx := context.Background()
	if err := p.Ensure(ctx); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	for i := 1; i < p.Size(); i++ {
		if err := p.fillSlot(ctx, i); err != nil {
			t.Fatalf("fillSlot(%d): %v", i, err)
		}
	}
}

func TestPoolRoundRobinAndKeyCache(t *testing.T) {
	p, _, actSeq := newTestPool(t, 3, StrategyRoundRobin)
	mustFill(t, p)
	ctx := context.Background()

	// 连续取 6 次，应在 3 台设备间均匀轮询，且每台只激活 1 次密钥（总计 3 次）。
	seen := map[int]int{}
	for i := 0; i < 6; i++ {
		sess, err := p.Acquire(ctx)
		if err != nil {
			t.Fatalf("Acquire #%d: %v", i, err)
		}
		if sess.ContentKey == "" {
			t.Fatalf("Acquire #%d 缺少内容密钥", i)
		}
		seen[sess.SlotIndex]++
	}
	for idx := 0; idx < 3; idx++ {
		if seen[idx] != 2 {
			t.Fatalf("轮询分布不均: slot %d = %d次, seen=%v", idx, seen[idx], seen)
		}
	}
	if actSeq.Load() != 3 {
		t.Fatalf("密钥应缓存于内存，实际激活 %d 次，期望 3", actSeq.Load())
	}
}

func TestPoolSoftSwitchAndDeadThreshold(t *testing.T) {
	p, _, _ := newTestPool(t, 3, StrategySticky)
	mustFill(t, p)
	ctx := context.Background()

	first := p.ActiveDevice().DeviceID

	// 第一次失败：有备槽时做软切换（不把槽 0 判 dead），调用方可立刻重试成功。
	res, err := p.ReportFailure(ctx, first, "HTTP 403")
	if err != nil || res.Action != ActionSwitched || !res.Switched {
		t.Fatalf("首次失败有备槽应软切换: res=%+v err=%v", res, err)
	}
	if p.State().Slots[0].Health != SlotHealthy || p.State().Slots[0].FailureStreak != 1 {
		t.Fatalf("首次失败不应判 dead，应记 streak=1: %+v", p.State().Slots[0])
	}
	second := res.Session.Device.DeviceID
	if second == first {
		t.Fatal("软切换后应使用不同设备")
	}

	// unverified 护栏：刚切换后新设备也失败，应停止切换避免雪崩。
	res, err = p.ReportFailure(ctx, second, "HTTP 403")
	if err != nil || res.Action != ActionStop {
		t.Fatalf("unverified 期间应停止切换: res=%+v err=%v", res, err)
	}

	// 新设备成功一次解锁护栏，再切回槽 0 让其二次失败判 dead。
	p.ReportSuccess(second)
	res, err = p.ReportFailure(ctx, first, "HTTP 403")
	if err != nil || res.Action != ActionSwitched {
		t.Fatalf("槽 0 第二次失败应判 dead 并切换: res=%+v err=%v", res, err)
	}
	if p.State().Slots[0].Health != SlotDead || p.State().Slots[0].RefillCooldownUntil == 0 {
		t.Fatalf("槽 0 应标记 dead 并记录冷却: %+v", p.State().Slots[0])
	}

	// 并发去重：迟到的槽 0 失败报告不应惩罚当前健康设备。
	curActive := p.ActiveDevice().DeviceID
	res, err = p.ReportFailure(ctx, first, "late 403")
	if err != nil || res.Action != ActionAlreadySwitched {
		t.Fatalf("已 dead 设备的迟到报错应返回 ActionAlreadySwitched: res=%+v err=%v", res, err)
	}
	if p.ActiveDevice().DeviceID != curActive {
		t.Fatal("迟到报错不应切走当前健康设备")
	}
}

func TestPoolSingleSlotRetryThenExhausted(t *testing.T) {
	p, _, _ := newTestPool(t, 1, StrategySticky)
	mustFill(t, p)
	ctx := context.Background()
	devID := p.ActiveDevice().DeviceID

	// 唯一槽位第 1 次失败：返回 ActionRetrySame 允许退避重试。
	res, err := p.ReportFailure(ctx, devID, "403")
	if err != nil || res.Action != ActionRetrySame {
		t.Fatalf("单槽首次失败应允许重试: res=%+v err=%v", res, err)
	}

	// 第 2 次失败：判 dead 并返回 ErrExhausted + 调度自动重置。
	res, err = p.ReportFailure(ctx, devID, "403")
	if !errors.Is(err, ErrExhausted) || res.Action != ActionStop {
		t.Fatalf("池耗尽应返回 ErrExhausted: res=%+v err=%v", res, err)
	}
	if p.State().AutoResetAt == 0 {
		t.Fatal("耗尽后应调度自动重置")
	}
}

func TestPoolRotateNextDoesNotKillDevice(t *testing.T) {
	p, _, _ := newTestPool(t, 3, StrategySticky)
	mustFill(t, p)
	ctx := context.Background()

	sess, err := p.RotateNext(ctx)
	if err != nil || sess.SlotIndex != 1 {
		t.Fatalf("RotateNext 应切到槽 1: sess=%+v err=%v", sess, err)
	}
	if p.State().Slots[0].Health != SlotHealthy || p.State().Slots[0].FailureStreak != 0 {
		t.Fatalf("手动轮换不应损坏原槽健康状态: %+v", p.State().Slots[0])
	}
}

func TestPoolCascadeActivationFailover(t *testing.T) {
	p, _, _ := newTestPool(t, 3, StrategySticky)
	mustFill(t, p)
	ctx := context.Background()

	// 让槽 1 激活密钥失败，槽 2 正常。
	badID := p.State().Slots[1].Device.DeviceID
	origActivate := p.activateFn
	p.activateFn = func(ctx context.Context, st *DeviceState) (string, error) {
		if st.DeviceID == badID {
			return "", errors.New("registerkey boom")
		}
		return origActivate(ctx, st)
	}

	// 槽 0 故障切换时应自动跳过激活失败的槽 1，直接激活槽 2。
	res, err := p.ReportFailure(ctx, p.State().Slots[0].Device.DeviceID, "403")
	if err != nil || res.Session == nil || res.Session.SlotIndex != 2 {
		t.Fatalf("应级联切换到槽 2: res=%+v err=%v", res, err)
	}
}

func TestPoolPersistReloadAndAdopt(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "device.json")
	if err := SaveDeviceFile(legacy, &DeviceState{DeviceID: "1234567890", InstallID: "987654321", Model: "ANA-AN00"}); err != nil {
		t.Fatalf("SaveDeviceFile: %v", err)
	}

	p := New(Options{
		Path: filepath.Join(dir, "pool.json"),
		Size: 3,
		Activate: func(ctx context.Context, st *DeviceState) (string, error) {
			return "MEM_KEY", nil
		},
	})
	if err := p.AdoptDeviceFile(legacy); err != nil {
		t.Fatalf("AdoptDeviceFile: %v", err)
	}
	if got := p.ActiveDevice(); got == nil || got.DeviceID != "1234567890" {
		t.Fatalf("迁移失败: %+v", got)
	}

	// 重新加载验证持久化，且不落盘内容密钥。
	q := New(Options{Path: p.path, Size: 3})
	if err := q.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(q.State().Slots) != 1 || q.State().Slots[0].Device.DeviceID != "1234567890" {
		t.Fatalf("重载状态异常: %+v", q.State())
	}
}

func TestPoolRefillCooldownAndAutoMaintenance(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p, _, _ := newTestPool(t, 2, StrategySticky)
	p.now = func() time.Time { return now }
	mustFill(t, p)
	ctx := context.Background()

	// 槽 0 标记 dead 且冷却 24h
	p.mu.Lock()
	p.state.Slots[0].Health = SlotDead
	p.state.Slots[0].RefillCooldownUntil = now.Add(refillCooldown).UnixMilli()
	p.state.ActiveIndex = 1
	p.mu.Unlock()

	if err := p.Refill(ctx, 0); err == nil {
		t.Fatal("冷却期内 Refill 应被拒绝")
	}

	// 推进 24h 后后台维护应自动补员槽 0。
	now = now.Add(refillCooldown + time.Second)
	p.runMaintenanceOnce(ctx)
	if s := p.State().Slots[0]; s.Health != SlotHealthy {
		t.Fatalf("冷却到期后维护任务应自动补员槽 0: %+v", s)
	}
}

func TestPoolResizeExpandAndShrink(t *testing.T) {
	p, _, _ := newTestPool(t, 3, StrategyRoundRobin)
	mustFill(t, p)
	ctx := context.Background()

	if err := p.Resize(0); err == nil {
		t.Fatal("容量 0 应被拒绝")
	}
	if err := p.Resize(MaxSize + 1); err == nil {
		t.Fatal("超过 MaxSize 应被拒绝")
	}

	// 扩容 3 -> 8，再手动补齐新槽
	if err := p.Resize(8); err != nil {
		t.Fatalf("Resize(8): %v", err)
	}
	if p.Size() != 8 {
		t.Fatalf("Size=%d, want 8", p.Size())
	}
	for i := 3; i < 8; i++ {
		if err := p.fillSlot(ctx, i); err != nil {
			t.Fatalf("fillSlot(%d): %v", i, err)
		}
	}
	if got := len(p.State().Slots); got != 8 {
		t.Fatalf("扩容补槽后槽位数=%d, want 8", got)
	}

	// 把槽 0 标为 dead，活跃切到槽 6，再缩容到 2：应保留活跃槽 6 和另一个健康槽
	p.mu.Lock()
	p.state.Slots[0].Health = SlotDead
	p.state.ActiveIndex = 6
	activeID := p.state.Slots[6].Device.DeviceID
	p.mu.Unlock()

	if err := p.Resize(2); err != nil {
		t.Fatalf("Resize(2): %v", err)
	}
	st := p.State()
	if p.Size() != 2 || len(st.Slots) != 2 {
		t.Fatalf("缩容后容量/槽位数异常: size=%d slots=%d", p.Size(), len(st.Slots))
	}
	if got := p.ActiveDevice(); got == nil || got.DeviceID != activeID {
		t.Fatalf("缩容应保留当前活跃设备 %s, got=%+v", activeID, got)
	}
	for _, s := range st.Slots {
		if s.Health != SlotHealthy {
			t.Fatalf("缩容应优先淘汰 dead 槽: %+v", st.Slots)
		}
	}
}

func TestPoolUnverifiedDoesNotDeadlockRemainingHealthySlots(t *testing.T) {
	p, _, _ := newTestPool(t, 4, StrategySticky)
	mustFill(t, p)
	ctx := context.Background()

	slot0 := p.State().Slots[0].Device.DeviceID
	slot1 := p.State().Slots[1].Device.DeviceID
	slot2 := p.State().Slots[2].Device.DeviceID

	// 槽 0 失败 -> 软切到槽 1；槽 1 紧接着失败触发单轮 unverified 刹车。
	res1, err := p.ReportFailure(ctx, slot0, "code=110 ILLEGAL_ACCESS")
	if err != nil || res1.Action != ActionSwitched || res1.Session.Device.DeviceID != slot1 {
		t.Fatalf("槽 0 失败应切到槽 1: res=%+v err=%v", res1, err)
	}
	res2, err := p.ReportFailure(ctx, slot1, "code=110 ILLEGAL_ACCESS")
	if err != nil || res2.Action != ActionStop {
		t.Fatalf("连续切槽失败当轮应刹车: res=%+v err=%v", res2, err)
	}

	// 下一轮请求 Acquire 不应永久卡死在故障的槽 1，而应自动推进到健康的槽 2。
	nextSess, err := p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire 失败: %v", err)
	}
	if nextSess.Device.DeviceID != slot2 {
		t.Fatalf("下一轮请求应推进到健康槽 2 (%s)，实际仍卡在 %s", slot2, nextSess.Device.DeviceID)
	}
}

