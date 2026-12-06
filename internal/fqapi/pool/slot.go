package pool

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// DeviceState 是可持久化的设备身份。
//
// 只保存注册得到的标识与展示用的机型字段；内容密钥不落盘，
// 运行期在内存中按槽位缓存，进程重启后重新申请。
type DeviceState struct {
	DeviceID   string `json:"device_id"`
	InstallID  string `json:"install_id"`
	CDID       string `json:"cdid"`
	Brand      string `json:"brand"`
	Model      string `json:"model"`
	OSVersion  string `json:"os_version"`
	DPI        string `json:"dpi"`
	Resolution string `json:"resolution"`
}

// SlotHealth 是槽位健康状态。
type SlotHealth string

const (
	SlotHealthy SlotHealth = "healthy"
	SlotDead    SlotHealth = "dead"
)

// Strategy 控制健康设备的选取方式。
type Strategy string

const (
	// StrategyRoundRobin 在所有健康槽位之间轮询分摊请求压力。
	StrategyRoundRobin Strategy = "round-robin"
	// StrategySticky 固定使用当前活跃槽位，仅在异常时切换。
	StrategySticky Strategy = "sticky"
)

// ParseStrategy 规范化策略名，未知值退回轮询策略。
func ParseStrategy(s string) Strategy {
	if s == string(StrategySticky) {
		return StrategySticky
	}
	return StrategyRoundRobin
}

// PoolSlot 是设备池里的一个槽位。
type PoolSlot struct {
	Index               int          `json:"index"`
	Device              *DeviceState `json:"device"`
	DeviceType          string       `json:"device_type,omitempty"`
	VIPExpireAt         int64        `json:"vip_expire_at,omitempty"`
	Health              SlotHealth   `json:"health"`
	FailureStreak       int          `json:"failure_streak"`
	LastFailureAt       int64        `json:"last_failure_at,omitempty"`
	LastSuccessAt       int64        `json:"last_success_at,omitempty"`
	RegisteredAt        int64        `json:"registered_at"`
	RefillCooldownUntil int64        `json:"refill_cooldown_until,omitempty"`
	SoftCooldownUntil   int64        `json:"soft_cooldown_until,omitempty"`

	// contentKey 仅驻留内存，不持久化到磁盘，异常或切槽失效时清空。
	contentKey string
}

// PoolState 是设备池的持久化形态。
type PoolState struct {
	Slots           []*PoolSlot `json:"slots"`
	ActiveIndex     int         `json:"active_index"`
	LastAutoResetAt int64       `json:"last_auto_reset_at,omitempty"`
	AutoResetAt     int64       `json:"auto_reset_at,omitempty"`
}

// Session 是单次请求使用的不可变设备与内容密钥快照。
//
// 把设备与内容密钥绑定成一次快照，彻底避免「并发轮换导致旧密钥解新密文」的竞态。
type Session struct {
	SlotIndex  int
	Device     DeviceState
	ContentKey string
}

// RotateAction 表示失败上报后的调度动作。
type RotateAction int

const (
	// ActionStop 不再重试（例如触发 unverified 护栏，说明问题大概率在出口 IP 或上游整体故障）。
	ActionStop RotateAction = iota
	// ActionRetrySame 尚无其他健康槽位，允许短暂退避后在当前设备再试一次。
	ActionRetrySame
	// ActionSwitched 已切换到新健康槽位，调用方可直接用新会话重试。
	ActionSwitched
	// ActionAlreadySwitched 并发请求已由其他协程切走，调用方直接用当前健康会话重试。
	ActionAlreadySwitched
)

// RotateResult 是 ReportFailure 的返回结果。
type RotateResult struct {
	Action   RotateAction
	Session  *Session
	Switched bool
}

// LoadDeviceFile 从磁盘读取旧版单设备身份；文件不存在时返回 (nil, nil)。
func LoadDeviceFile(path string) (*DeviceState, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var st DeviceState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	if st.DeviceID == "" {
		return nil, nil
	}
	return &st, nil
}

// SaveDeviceFile 把设备身份写入磁盘（权限 0600，含目录创建）。
func SaveDeviceFile(path string, st *DeviceState) error {
	if path == "" || st == nil || st.DeviceID == "" {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
