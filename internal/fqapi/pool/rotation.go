package pool

import (
	"context"
	"fmt"
	"time"
)

const softSlotCooldown = 30 * time.Second

// Acquire 按当前策略获取一个可用设备的不可变会话快照（设备身份 + 内存密钥）。
func (p *DevicePool) Acquire(ctx context.Context) (*Session, error) {
	p.mu.Lock()
	n := len(p.state.Slots)
	if n == 0 {
		p.mu.Unlock()
		if err := p.Ensure(ctx); err != nil {
			return nil, err
		}
		p.mu.Lock()
		n = len(p.state.Slots)
	}
	if n == 0 {
		p.mu.Unlock()
		return nil, ErrExhausted
	}

	nowMs := p.now().UnixMilli()
	var startIdx int
	if p.strategy == StrategyRoundRobin {
		idx := p.nextHealthyFromLocked(p.rrCursor)
		if idx < 0 {
			p.mu.Unlock()
			p.scheduleAutoReset()
			return nil, ErrExhausted
		}
		p.rrCursor = idx
		startIdx = idx
	} else {
		slot := p.activeSlotLocked()
		if slot != nil && slot.Health == SlotHealthy && slot.Device != nil && slot.SoftCooldownUntil <= nowMs {
			startIdx = p.state.ActiveIndex
		} else {
			idx := p.nextHealthyFromLocked(p.state.ActiveIndex)
			if idx < 0 {
				p.mu.Unlock()
				p.scheduleAutoReset()
				return nil, ErrExhausted
			}
			p.state.ActiveIndex = idx
			_ = p.saveLocked()
			startIdx = idx
		}
	}
	p.mu.Unlock()

	return p.activateFirstHealthy(ctx, startIdx)
}

// activateFirstHealthy 从 startIdx 开始级联尝试激活健康槽位。
func (p *DevicePool) activateFirstHealthy(ctx context.Context, startIdx int) (*Session, error) {
	p.mu.Lock()
	n := len(p.state.Slots)
	candidates := make([]int, 0, n)
	for offset := 0; offset < n; offset++ {
		idx := (startIdx + offset) % n
		s := p.state.Slots[idx]
		if s != nil && s.Health == SlotHealthy && s.Device != nil {
			candidates = append(candidates, idx)
		}
	}
	p.mu.Unlock()

	if len(candidates) == 0 {
		return nil, ErrExhausted
	}

	var lastErr error
	for _, idx := range candidates {
		sess, err := p.ensureSlotSession(ctx, idx)
		if err == nil {
			p.mu.Lock()
			if p.state.ActiveIndex != idx && p.strategy == StrategySticky {
				p.state.ActiveIndex = idx
				_ = p.saveLocked()
			}
			p.mu.Unlock()
			return sess, nil
		}
		lastErr = err
		p.log("设备池: 槽 %d 激活失败，尝试下一健康槽: %v", idx, err)
	}
	return nil, lastErr
}

// ensureSlotSession 串行化激活指定槽位的内容密钥并缓存于内存。
func (p *DevicePool) ensureSlotSession(ctx context.Context, idx int) (*Session, error) {
	p.mu.Lock()
	if idx < 0 || idx >= len(p.state.Slots) || p.state.Slots[idx] == nil || p.state.Slots[idx].Device == nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("槽 %d 无可用设备", idx)
	}
	slot := p.state.Slots[idx]
	if slot.contentKey != "" {
		sess := &Session{SlotIndex: idx, Device: *slot.Device, ContentKey: slot.contentKey}
		p.mu.Unlock()
		return sess, nil
	}
	devCopy := *slot.Device
	p.mu.Unlock()

	p.activateMu.Lock()
	defer p.activateMu.Unlock()

	p.mu.Lock()
	if idx < len(p.state.Slots) && p.state.Slots[idx] != nil && p.state.Slots[idx].Device != nil &&
		p.state.Slots[idx].Device.DeviceID == devCopy.DeviceID && p.state.Slots[idx].contentKey != "" {
		sess := &Session{SlotIndex: idx, Device: *p.state.Slots[idx].Device, ContentKey: p.state.Slots[idx].contentKey}
		p.mu.Unlock()
		return sess, nil
	}
	p.mu.Unlock()

	if p.activateFn == nil {
		return &Session{SlotIndex: idx, Device: devCopy}, nil
	}

	p.activating.Store(true)
	key, err := p.activateFn(ctx, &devCopy)
	p.activating.Store(false)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if idx < len(p.state.Slots) && p.state.Slots[idx] != nil && p.state.Slots[idx].Device != nil &&
		p.state.Slots[idx].Device.DeviceID == devCopy.DeviceID {
		p.state.Slots[idx].contentKey = key
	}
	p.mu.Unlock()

	return &Session{SlotIndex: idx, Device: devCopy, ContentKey: key}, nil
}

// ReportSuccess 上报一次成功请求：重置该设备的失败计数并解除 unverified 护栏。
func (p *DevicePool) ReportSuccess(deviceID string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.unverified = false
	slot := p.findSlotByDeviceLocked(deviceID)
	if slot == nil {
		slot = p.activeSlotLocked()
	}
	if slot == nil {
		return
	}
	if slot.FailureStreak != 0 || slot.LastSuccessAt == 0 || slot.SoftCooldownUntil != 0 {
		slot.FailureStreak = 0
		slot.SoftCooldownUntil = 0
		slot.LastSuccessAt = p.now().UnixMilli()
		_ = p.saveLocked()
	}
}

// ReportFailure 在设备命中 403/风控空响应时记录失败并执行软切换、判 dead 切换或熔断止损。
func (p *DevicePool) ReportFailure(ctx context.Context, failedDeviceID, reason string) (RotateResult, error) {
	p.mu.Lock()
	if len(p.state.Slots) == 0 {
		p.mu.Unlock()
		if err := p.Ensure(ctx); err != nil {
			return RotateResult{Action: ActionStop}, err
		}
		sess, err := p.Acquire(ctx)
		if err != nil {
			return RotateResult{Action: ActionStop}, err
		}
		return RotateResult{Action: ActionSwitched, Session: sess, Switched: true}, nil
	}

	slot := p.findSlotByDeviceLocked(failedDeviceID)
	if slot == nil {
		slot = p.activeSlotLocked()
	}
	if slot == nil {
		p.mu.Unlock()
		return RotateResult{Action: ActionStop}, ErrExhausted
	}

	if failedDeviceID != "" && slot.Health == SlotDead {
		next := p.nextHealthyFromLocked(slot.Index)
		p.mu.Unlock()
		if next < 0 {
			p.scheduleAutoReset()
			return RotateResult{Action: ActionStop}, ErrExhausted
		}
		sess, err := p.activateFirstHealthy(ctx, next)
		if err != nil {
			return RotateResult{Action: ActionStop}, err
		}
		return RotateResult{Action: ActionAlreadySwitched, Session: sess, Switched: true}, nil
	}

	nowMs := p.now().UnixMilli()
	if p.unverified {
		// 单轮刹车防止同一请求雪崩打穿全池，但同时标记当前故障槽进入软冷却并把游标推进到下一健康槽，避免永久死锁。
		p.unverified = false
		slot.contentKey = ""
		if slot.FailureStreak < failureThreshold-1 {
			slot.FailureStreak++
		}
		slot.LastFailureAt = nowMs
		slot.SoftCooldownUntil = p.now().Add(softSlotCooldown).UnixMilli()
		if next := p.nextOtherHealthyLocked(slot.Index); next >= 0 {
			p.state.ActiveIndex = next
			p.rrCursor = next
		}
		_ = p.saveLocked()
		p.mu.Unlock()
		p.log("设备池: 换设备后仍未成功，本轮止损并预切下一健康槽（%s）", truncateReason(reason))
		return RotateResult{Action: ActionStop}, nil
	}

	slot.contentKey = ""
	slot.FailureStreak++
	slot.LastFailureAt = nowMs
	slot.SoftCooldownUntil = p.now().Add(softSlotCooldown).UnixMilli()
	failedIdx := slot.Index
	failedID := slotDeviceID(slot)

	if slot.FailureStreak < failureThreshold {
		next := p.nextOtherHealthyLocked(failedIdx)
		if next >= 0 {
			p.state.ActiveIndex = next
			p.rrCursor = next
			p.unverified = true
			_ = p.saveLocked()
			p.mu.Unlock()

			p.log("设备池: 设备 %s 失败 %d/%d（%s），软切换到槽 %d",
				failedID, slot.FailureStreak, failureThreshold, truncateReason(reason), next)
			sess, err := p.activateFirstHealthy(ctx, next)
			if err != nil {
				return RotateResult{Action: ActionStop}, err
			}
			p.notifySwitch(&sess.Device)
			return RotateResult{Action: ActionSwitched, Session: sess, Switched: true}, nil
		}
		_ = p.saveLocked()
		p.mu.Unlock()
		p.log("设备池: 设备 %s 失败 %d/%d（%s），无备槽可切，允许重试一次",
			failedID, slot.FailureStreak, failureThreshold, truncateReason(reason))
		return RotateResult{Action: ActionRetrySame}, nil
	}

	slot.Health = SlotDead
	slot.RefillCooldownUntil = p.now().Add(refillCooldown).UnixMilli()
	next := p.nextHealthyFromLocked(failedIdx)
	if next < 0 {
		_ = p.saveLocked()
		p.mu.Unlock()
		p.log("设备池: 全部槽位判 dead，%s 后尝试整体重置", autoResetDelay)
		p.scheduleAutoReset()
		return RotateResult{Action: ActionStop}, ErrExhausted
	}

	p.state.ActiveIndex = next
	p.rrCursor = next
	p.unverified = true
	_ = p.saveLocked()
	p.mu.Unlock()

	p.log("设备池: 设备 %s 判 dead（%s），切换到槽 %d", failedID, truncateReason(reason), next)
	sess, err := p.activateFirstHealthy(ctx, next)
	if err != nil {
		return RotateResult{Action: ActionStop}, err
	}
	p.notifySwitch(&sess.Device)
	return RotateResult{Action: ActionSwitched, Session: sess, Switched: true}, nil
}

func (p *DevicePool) findSlotByDeviceLocked(deviceID string) *PoolSlot {
	if deviceID == "" {
		return nil
	}
	for _, s := range p.state.Slots {
		if s != nil && s.Device != nil && s.Device.DeviceID == deviceID {
			return s
		}
	}
	return nil
}

func (p *DevicePool) nextHealthyFromLocked(startIdx int) int {
	n := len(p.state.Slots)
	if n == 0 {
		return -1
	}
	nowMs := p.now().UnixMilli()
	fallback := -1
	for offset := 1; offset <= n; offset++ {
		idx := (startIdx + offset) % n
		if s := p.state.Slots[idx]; s != nil && s.Health == SlotHealthy && s.Device != nil {
			if s.SoftCooldownUntil <= nowMs {
				return idx
			}
			if fallback < 0 {
				fallback = idx
			}
		}
	}
	return fallback
}

func (p *DevicePool) nextOtherHealthyLocked(excludeIdx int) int {
	n := len(p.state.Slots)
	nowMs := p.now().UnixMilli()
	fallback := -1
	for offset := 1; offset < n; offset++ {
		idx := (excludeIdx + offset) % n
		if s := p.state.Slots[idx]; s != nil && s.Health == SlotHealthy && s.Device != nil {
			if s.SoftCooldownUntil <= nowMs {
				return idx
			}
			if fallback < 0 {
				fallback = idx
			}
		}
	}
	return fallback
}
