package pool

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// RotateNext 手动平滑切到下一台健康设备（不增加失败计数、不把当前设备判 dead）。
func (p *DevicePool) RotateNext(ctx context.Context) (*Session, error) {
	p.mu.Lock()
	next := p.nextOtherHealthyLocked(p.state.ActiveIndex)
	if next < 0 {
		cur := p.activeSlotLocked()
		if cur != nil && cur.Health == SlotHealthy && cur.Device != nil {
			next = cur.Index
		} else {
			p.mu.Unlock()
			return nil, ErrExhausted
		}
	}
	p.state.ActiveIndex = next
	p.rrCursor = next
	p.state.Slots[next].FailureStreak = 0
	p.unverified = false
	_ = p.saveLocked()
	p.mu.Unlock()

	sess, err := p.activateFirstHealthy(ctx, next)
	if err != nil {
		return nil, err
	}
	p.log("设备池: 手动轮换到槽 %d（%s）", sess.SlotIndex, sess.Device.DeviceID)
	p.notifySwitch(&sess.Device)
	return sess, nil
}

// SwitchTo 手动切到指定健康槽位。
func (p *DevicePool) SwitchTo(ctx context.Context, index int) error {
	p.mu.Lock()
	if index < 0 || index >= len(p.state.Slots) || p.state.Slots[index] == nil {
		p.mu.Unlock()
		return fmt.Errorf("槽 %d 不存在", index)
	}
	slot := p.state.Slots[index]
	if slot.Health != SlotHealthy || slot.Device == nil {
		p.mu.Unlock()
		return fmt.Errorf("槽 %d 已 dead，请先补员", index)
	}
	p.state.ActiveIndex = index
	p.rrCursor = index
	slot.FailureStreak = 0
	p.unverified = false
	_ = p.saveLocked()
	p.mu.Unlock()

	sess, err := p.ensureSlotSession(ctx, index)
	if err != nil {
		return err
	}
	p.log("设备池: 手动切换到槽 %d（%s）", index, sess.Device.DeviceID)
	p.notifySwitch(&sess.Device)
	return nil
}

// Refill 在指定 dead 槽位重新注册一台新设备（24h 冷却保护）。
func (p *DevicePool) Refill(ctx context.Context, index int) error {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.Lock()
	if index < 0 || index >= p.size {
		p.mu.Unlock()
		return fmt.Errorf("槽 %d 不存在（池容量 %d）", index, p.size)
	}
	if index >= len(p.state.Slots) || p.state.Slots[index] == nil {
		p.mu.Unlock()
		return fmt.Errorf("槽 %d 尚未注册", index)
	}
	slot := p.state.Slots[index]
	if slot.Health == SlotHealthy {
		p.mu.Unlock()
		return fmt.Errorf("槽 %d 健康，不需要补员", index)
	}
	if remain := slot.RefillCooldownUntil - p.now().UnixMilli(); remain > 0 {
		p.mu.Unlock()
		return fmt.Errorf("槽 %d 补员冷却中，还剩 %d 分钟", index, (remain+59999)/60000)
	}
	wasActive := p.state.ActiveIndex == index
	noHealthy := p.nextHealthyFromLocked(index) < 0
	p.mu.Unlock()

	if p.provision == nil {
		return errors.New("未配置设备注册器")
	}
	newSlot, err := p.provision(ctx)
	if err != nil {
		return err
	}
	newSlot.Index = index

	p.mu.Lock()
	p.state.Slots[index] = newSlot
	p.normalizeLocked()
	_ = p.saveLocked()
	p.mu.Unlock()

	p.log("设备池: 槽 %d 补员完成（%s）", index, slotDeviceID(newSlot))
	if wasActive || noHealthy {
		return p.SwitchTo(ctx, index)
	}
	return nil
}

// Resize 运行时调整设备池目标槽位数（1..MaxSize）。
//
// 扩容后由调用方触发 StartBackground 异步错峰补齐新槽；
// 缩容时优先保留当前活跃槽与健康槽，再截断多余槽位并持久化。
func (p *DevicePool) Resize(size int) error {
	if size < MinSize || size > MaxSize {
		return fmt.Errorf("设备池数量必须在 %d 到 %d 之间", MinSize, MaxSize)
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.Lock()
	oldSize := p.size
	p.size = size
	trimmed := false
	if len(p.state.Slots) > size {
		active := p.activeSlotLocked()
		kept := make([]*PoolSlot, 0, size)
		if active != nil && active.Device != nil {
			kept = append(kept, active)
		}
		for _, s := range p.state.Slots {
			if len(kept) >= size {
				break
			}
			if s == nil || s == active || s.Device == nil || s.Health != SlotHealthy {
				continue
			}
			kept = append(kept, s)
		}
		for _, s := range p.state.Slots {
			if len(kept) >= size {
				break
			}
			if s == nil || s == active || s.Device == nil || s.Health == SlotHealthy {
				continue
			}
			kept = append(kept, s)
		}
		p.state.Slots = kept
		p.state.ActiveIndex = 0
		p.rrCursor = 0
		p.normalizeLocked()
		trimmed = true
	}
	var err error
	if trimmed {
		err = p.saveLocked()
	}
	p.mu.Unlock()
	if err != nil {
		return err
	}
	if oldSize != size {
		p.log("设备池: 容量已从 %d 调整为 %d", oldSize, size)
	}
	return nil
}

// Reset 清空并重建整个池子。
func (p *DevicePool) Reset(ctx context.Context) error {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.Lock()
	p.state = PoolState{LastAutoResetAt: p.now().UnixMilli()}
	p.unverified = false
	p.rrCursor = 0
	p.resetOn = false
	_ = p.saveLocked()
	p.mu.Unlock()

	p.log("设备池: 已清空，开始重新注册")
	if err := p.provisionFirstLocked(ctx); err != nil {
		return err
	}
	if d := p.ActiveDevice(); d != nil {
		p.notifySwitch(d)
	}
	return nil
}

func (p *DevicePool) scheduleAutoReset() {
	p.mu.Lock()
	now := p.now()
	if p.state.AutoResetAt > now.UnixMilli() && p.resetOn {
		p.mu.Unlock()
		return
	}
	if last := p.state.LastAutoResetAt; last > 0 && now.Sub(time.UnixMilli(last)) < autoResetThrottle {
		p.mu.Unlock()
		p.log("设备池: 24h 内已自动重置过，跳过")
		return
	}
	if p.state.AutoResetAt <= now.UnixMilli() {
		p.state.AutoResetAt = now.Add(autoResetDelay).UnixMilli()
		_ = p.saveLocked()
	}
	delay := time.UnixMilli(p.state.AutoResetAt).Sub(now)
	if delay < 0 {
		delay = 0
	}
	p.resetOn = true
	p.mu.Unlock()

	p.bgMu.Lock()
	parent := p.bgCtx
	p.bgMu.Unlock()
	if parent == nil {
		parent = context.Background()
	}

	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-parent.Done():
			p.mu.Lock()
			p.resetOn = false
			p.mu.Unlock()
			return
		case <-timer.C:
		}

		ctx, cancel := context.WithTimeout(parent, 90*time.Second)
		defer cancel()
		if err := p.Reset(ctx); err != nil {
			p.mu.Lock()
			p.resetOn = false
			p.mu.Unlock()
			p.log("设备池: 自动重置失败: %v", err)
			return
		}
		p.log("设备池: 自动重置完成（%s），后台继续补齐其余槽位", p.Summary())
		p.fillWithContext(parent)
	}()
}
