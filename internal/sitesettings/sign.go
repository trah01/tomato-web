package sitesettings

import (
	"errors"
	"net/url"
	"strings"
)

const (
	// SignModePure 仅使用本地纯算签名（默认，无需外部服务）。
	SignModePure = "pure"
	// SignModeAuto 优先使用 unidbg 远程签名，异常时自动熔断回退纯算。
	SignModeAuto = "auto"
	// SignModeUnidbg 仅使用 unidbg 远程签名与正文服务，不回退纯算。
	SignModeUnidbg = "unidbg"

	// MinPoolSize / MaxPoolSize 限制站点设置可保存的设备池容量范围。
	MinPoolSize = 1
	MaxPoolSize = 20
)

// Sign 保存签名与正文取数渠道配置。
type Sign struct {
	Mode       string `json:"mode"`
	ServiceURL string `json:"serviceUrl"`
	NovelURL   string `json:"novelUrl"`
}

func normalizeSign(in Sign) Sign {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	switch mode {
	case SignModeAuto, SignModeUnidbg:
	default:
		mode = SignModePure
	}
	return Sign{
		Mode:       mode,
		ServiceURL: strings.TrimRight(strings.TrimSpace(in.ServiceURL), "/"),
		NovelURL:   strings.TrimRight(strings.TrimSpace(in.NovelURL), "/"),
	}
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("服务地址必须是有效的 http:// 或 https:// URL")
	}
	return nil
}

// SignConfig 返回当前签名渠道配置。
func (s *Settings) SignConfig() Sign {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return normalizeSign(s.file.Sign)
}

// SetSign 校验并持久化签名渠道配置。
func (s *Settings) SetSign(cfg Sign) error {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode != SignModePure && mode != SignModeAuto && mode != SignModeUnidbg {
		return errors.New("签名模式只能是 pure、auto 或 unidbg")
	}
	norm := Sign{
		Mode:       mode,
		ServiceURL: strings.TrimRight(strings.TrimSpace(cfg.ServiceURL), "/"),
		NovelURL:   strings.TrimRight(strings.TrimSpace(cfg.NovelURL), "/"),
	}
	if norm.Mode != SignModePure {
		if norm.ServiceURL == "" {
			return errors.New("使用 unidbg 渠道时必须填写远程签名服务地址")
		}
		if err := validateHTTPURL(norm.ServiceURL); err != nil {
			return err
		}
	} else if norm.ServiceURL != "" {
		if err := validateHTTPURL(norm.ServiceURL); err != nil {
			return err
		}
	}
	if norm.NovelURL != "" {
		if err := validateHTTPURL(norm.NovelURL); err != nil {
			return errors.New("正文服务地址格式无效，需为 http:// 或 https:// URL")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.file.Sign = norm
	return s.saveLocked()
}

// PoolSize 返回站点设置里持久化的设备池槽位数；0 表示使用启动参数默认值。
func (s *Settings) PoolSize() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.file.PoolSize < MinPoolSize || s.file.PoolSize > MaxPoolSize {
		return 0
	}
	return s.file.PoolSize
}

// SetPoolSize 校验并持久化设备池目标槽位数。
func (s *Settings) SetPoolSize(size int) error {
	if size < MinPoolSize || size > MaxPoolSize {
		return errors.New("设备池数量必须在 1 到 20 之间")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.file.PoolSize = size
	return s.saveLocked()
}
