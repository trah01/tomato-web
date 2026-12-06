package pool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Load 读取磁盘上的设备池；文件不存在时返回 nil。
func (p *DevicePool) Load() error {
	if p.path == "" {
		return nil
	}
	raw, err := os.ReadFile(p.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var st PoolState
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	p.mu.Lock()
	p.state = st
	p.normalizeLocked()
	p.mu.Unlock()
	return nil
}

// Save 把设备池写入磁盘（0600）。
func (p *DevicePool) Save() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.saveLocked()
}

func (p *DevicePool) saveLocked() error {
	if p.path == "" {
		return nil
	}
	if dir := filepath.Dir(p.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(p.state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.path, raw, 0o600)
}

// normalizeLocked 修正下标、补齐槽位序号、丢掉空槽。
func (p *DevicePool) normalizeLocked() {
	slots := make([]*PoolSlot, 0, len(p.state.Slots))
	for _, s := range p.state.Slots {
		if s == nil || s.Device == nil || s.Device.DeviceID == "" {
			continue
		}
		s.Index = len(slots)
		if s.Health == "" {
			s.Health = SlotHealthy
		}
		slots = append(slots, s)
	}
	p.state.Slots = slots
	if len(slots) == 0 {
		p.state.ActiveIndex = 0
		p.rrCursor = 0
		return
	}
	if p.state.ActiveIndex < 0 || p.state.ActiveIndex >= len(slots) {
		p.state.ActiveIndex = 0
	}
	if p.rrCursor < 0 || p.rrCursor >= len(slots) {
		p.rrCursor = p.state.ActiveIndex
	}
}

// AdoptDeviceFile 把旧版单设备身份（data/device.json）迁移成池子的第一个槽位。
func (p *DevicePool) AdoptDeviceFile(path string) error {
	if path == "" {
		return nil
	}
	st, err := LoadDeviceFile(path)
	if err != nil || st == nil {
		return err
	}
	p.mu.Lock()
	if len(p.state.Slots) > 0 {
		p.mu.Unlock()
		return nil
	}
	p.state.Slots = []*PoolSlot{{
		Index:        0,
		Device:       st,
		DeviceType:   st.Model,
		Health:       SlotHealthy,
		RegisteredAt: p.now().UnixMilli(),
	}}
	p.state.ActiveIndex = 0
	p.rrCursor = 0
	err = p.saveLocked()
	p.mu.Unlock()
	if err != nil {
		return err
	}
	p.log("设备池: 已从 %s 迁移设备 %s 到槽 0", path, st.DeviceID)
	return nil
}

// ActiveDevice 返回当前活跃设备身份副本（可能为 nil）。
func (p *DevicePool) ActiveDevice() *DeviceState {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.activeSlotLocked()
	if slot == nil || slot.Device == nil {
		return nil
	}
	st := *slot.Device
	return &st
}

// ActiveSession 返回当前活跃槽位快照（含已激活的内存密钥，未激活时 ContentKey 为空）。
func (p *DevicePool) ActiveSession() *Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.activeSlotLocked()
	if slot == nil || slot.Device == nil {
		return nil
	}
	return &Session{SlotIndex: slot.Index, Device: *slot.Device, ContentKey: slot.contentKey}
}

// HealthyCount 返回当前池内处于健康状态且未进入软冷却的槽位数。
func (p *DevicePool) HealthyCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	nowMs := p.now().UnixMilli()
	ready := 0
	for _, s := range p.state.Slots {
		if s != nil && s.Health == SlotHealthy && s.Device != nil && s.SoftCooldownUntil <= nowMs {
			ready++
		}
	}
	return ready
}

// State 返回池状态深拷贝。
func (p *DevicePool) State() PoolState {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := PoolState{
		ActiveIndex:     p.state.ActiveIndex,
		LastAutoResetAt: p.state.LastAutoResetAt,
		AutoResetAt:     p.state.AutoResetAt,
	}
	for _, s := range p.state.Slots {
		cp := *s
		cp.contentKey = ""
		if s.Device != nil {
			d := *s.Device
			cp.Device = &d
		}
		out.Slots = append(out.Slots, &cp)
	}
	return out
}

// Status 返回可直接序列化为 JSON 的池状态（不含任何密钥）。
func (p *DevicePool) Status() map[string]any {
	st := p.State()
	p.mu.Lock()
	size := p.size
	unverified := p.unverified
	strategy := p.strategy
	p.mu.Unlock()

	slots := make([]map[string]any, 0, len(st.Slots))
	healthy := 0
	for _, s := range st.Slots {
		if s.Health == SlotHealthy {
			healthy++
		}
		slots = append(slots, map[string]any{
			"index":          s.Index,
			"deviceId":       slotDeviceID(s),
			"deviceType":     s.DeviceType,
			"health":         s.Health,
			"failureStreak":  s.FailureStreak,
			"lastSuccessAt":  s.LastSuccessAt,
			"lastFailureAt":  s.LastFailureAt,
			"registeredAt":   s.RegisteredAt,
			"refillCooldown": s.RefillCooldownUntil,
			"vipExpireAt":    s.VIPExpireAt,
		})
	}

	out := map[string]any{
		"size":           size,
		"minSize":        MinSize,
		"maxSize":        MaxSize,
		"strategy":       strategy,
		"activeIndex":    st.ActiveIndex,
		"healthy":        healthy,
		"slots":          slots,
		"unverified":     unverified,
		"lastAutoReset":  st.LastAutoResetAt,
		"autoResetAt":    st.AutoResetAt,
		"failureLimit":   failureThreshold,
		"refillCooldown": int64(refillCooldown / time.Second),
	}
	if d := p.ActiveDevice(); d != nil {
		out["activeDeviceId"] = d.DeviceID
	}
	return out
}

// Summary 返回启动日志摘要。
func (p *DevicePool) Summary() string {
	st := p.State()
	healthy := 0
	for _, s := range st.Slots {
		if s.Health == SlotHealthy {
			healthy++
		}
	}
	active := ""
	if st.ActiveIndex >= 0 && st.ActiveIndex < len(st.Slots) {
		active = slotDeviceID(st.Slots[st.ActiveIndex])
	}
	return fmt.Sprintf("%d/%d 健康，策略 %s，当前槽 %d（%s）", healthy, len(st.Slots), p.Strategy(), st.ActiveIndex, active)
}
