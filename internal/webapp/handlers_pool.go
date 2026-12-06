package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/signer"
	"github.com/local/fanqieweb/internal/sitesettings"
)

// ---- 签名渠道热切换 ----

func (s *App) applySignConfig(ctx context.Context, cfg sitesettings.Sign) (bool, error) {
	pure := signer.NewPureSigner()
	var (
		activeSigner signer.Signer = pure
		fb           *signer.FallbackSigner
		novel        *fqapi.NovelService
		strictNovel  bool
		reachable    bool
		healthErr    error
	)

	if cfg.Mode != sitesettings.SignModePure && cfg.ServiceURL != "" {
		rs := signer.NewRemoteSigner(cfg.ServiceURL, 15*time.Second)
		hctx, hcancel := context.WithTimeout(ctx, 4*time.Second)
		healthErr = rs.Health(hctx)
		hcancel()
		reachable = healthErr == nil

		novelAddr := firstNonEmpty(cfg.NovelURL, cfg.ServiceURL)
		novel = fqapi.NewNovelService(novelAddr, 45*time.Second)
		if cfg.Mode == sitesettings.SignModeAuto {
			fb = &signer.FallbackSigner{Primary: rs, Fallback: pure}
			if !reachable {
				rs.Breaker().TripOpen("探活失败: " + healthErr.Error())
				if cfg.NovelURL == "" {
					novel.Breaker().TripOpen("探活失败，等待冷却恢复")
				}
			}
		} else {
			// unidbg 严格模式：仅使用远程签名与正文服务，不静默退回纯算。
			fb = &signer.FallbackSigner{Primary: rs, Fallback: nil}
			strictNovel = true
		}
		activeSigner = fb
	}

	s.api.SetSigner(activeSigner)
	if s.prefetch != nil {
		s.prefetch.SetNovelMode(novel, strictNovel)
		s.prefetch.ResetRateLimit()
	}
	if s.pool != nil {
		if novel != nil {
			n := novel
			s.pool.SetOnSwitch(func(st *pool.DeviceState) {
				s.syncDeviceToNovel(n, st)
			})
			if reachable {
				if active := s.pool.ActiveDevice(); active != nil {
					go s.syncDeviceToNovel(n, active)
				}
			}
		} else {
			s.pool.SetOnSwitch(nil)
		}
	}

	s.signMu.Lock()
	s.signMode = cfg.Mode
	s.signURL = cfg.ServiceURL
	s.novelURL = cfg.NovelURL
	s.fallbackSigner = fb
	s.novel = novel
	s.signMu.Unlock()

	return reachable, healthErr
}

func (s *App) syncDeviceToNovel(n *fqapi.NovelService, st *pool.DeviceState) {
	if n == nil || st == nil || st.DeviceID == "" {
		return
	}
	payload := fqapi.SignerDeviceFromState(st)
	if s.pool != nil {
		if sess := s.pool.ActiveSession(); sess != nil && sess.Device.DeviceID == st.DeviceID && sess.ContentKey != "" {
			payload = fqapi.SignerDeviceFromSession(sess)
		}
	}
	parent := s.rootCtx
	if parent == nil {
		parent = context.Background()
	}
	syncCtx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	if err := n.UpdateDevice(syncCtx, payload); err != nil {
		s.logger.Printf("同步设备到签名服务失败: %v", err)
		return
	}
	s.logger.Printf("已把设备 %s 同步到签名服务", st.DeviceID)
}

func (s *App) syncActiveDeviceToNovel() {
	if s.pool == nil {
		return
	}
	s.signMu.RLock()
	n := s.novel
	s.signMu.RUnlock()
	if n == nil {
		return
	}
	if active := s.pool.ActiveDevice(); active != nil {
		s.syncDeviceToNovel(n, active)
	}
}

func (s *App) signStatusSnapshot() map[string]any {
	s.signMu.RLock()
	mode := s.signMode
	signURL := s.signURL
	novelURL := s.novelURL
	fb := s.fallbackSigner
	novel := s.novel
	s.signMu.RUnlock()

	if mode == "" {
		mode = sitesettings.SignModePure
	}
	unidbgUp := fb != nil && fb.PrimaryAvailable()
	resp := map[string]any{
		"mode":           mode,
		"pure":           mode != sitesettings.SignModeUnidbg,
		"unidbg":         unidbgUp,
		"serviceURL":     signURL,
		"novelURL":       novelURL,
		"novelService":   novel != nil,
		"novelAvailable": novel != nil && novel.Available(),
		"fallbackToPure": mode == sitesettings.SignModeAuto,
		"labels": map[string]string{
			"pure":   "纯算签名（本地计算，无需外部服务）",
			"auto":   "优先 unidbg 远程签名（异常自动熔断回退纯算）",
			"unidbg": "仅使用 unidbg 远程签名（不回退纯算）",
		},
	}
	if fb != nil {
		if snap := fb.PrimaryBreakerSnapshot(); snap != nil {
			resp["breaker"] = snap
		}
	}
	if novel != nil && novel.Breaker() != nil {
		resp["novelBreaker"] = novel.Breaker().Snapshot()
	}
	return resp
}

func (s *App) handleSignStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.signStatusSnapshot())
}

// handleSettingsSign 运行时测试或保存并切换签名渠道（无需重启服务）。
// POST /api/settings/sign {"mode":"pure"|"auto"|"unidbg","serviceUrl":"http://...","novelUrl":"","testOnly":false}
func (s *App) handleSettingsSign(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Mode       string `json:"mode"`
		ServiceURL string `json:"serviceUrl"`
		NovelURL   string `json:"novelUrl"`
		TestOnly   bool   `json:"testOnly"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求内容不完整"})
		return
	}
	cfg := sitesettings.Sign{
		Mode:       req.Mode,
		ServiceURL: strings.TrimSpace(req.ServiceURL),
		NovelURL:   strings.TrimSpace(req.NovelURL),
	}

	if req.TestOnly {
		if cfg.ServiceURL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先填写远程签名服务地址"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		rs := signer.NewRemoteSigner(cfg.ServiceURL, 5*time.Second)
		if err := rs.Health(ctx); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"reachable": false,
				"error":     "连接失败：" + err.Error(),
			})
			return
		}
		if cfg.NovelURL != "" && cfg.NovelURL != cfg.ServiceURL {
			ns := fqapi.NewNovelService(cfg.NovelURL, 5*time.Second)
			if err := ns.Health(ctx); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"ok":        false,
					"reachable": false,
					"error":     "签名服务可用，但正文服务不可达：" + err.Error(),
				})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reachable": true})
		return
	}

	if err := s.settings.SetSign(cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	saved := s.settings.SignConfig()
	reachable, healthErr := s.applySignConfig(r.Context(), saved)
	s.logger.Printf("签名渠道已切换为 %s（service=%s, reachable=%v）", saved.Mode, saved.ServiceURL, reachable)

	resp := map[string]any{
		"ok":        true,
		"reachable": reachable,
		"settings":  s.settings.View(),
		"sign":      s.signStatusSnapshot(),
	}
	if healthErr != nil {
		resp["warning"] = healthErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- 设备池管理接口 ----

func (s *App) handleDevicePool(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
			"detail":  "未启用设备池（-device-pool 为空）",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
		"pool":    s.pool.Status(),
	})
}

func (s *App) handleDevicePoolRotate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "未启用设备池"})
		return
	}
	var req struct {
		Index *int `json:"index"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	if req.Index != nil {
		if err := s.pool.SwitchTo(ctx, *req.Index); err != nil {
			writeErr(w, http.StatusBadRequest, "切换设备失败", err)
			return
		}
	} else {
		if _, err := s.pool.RotateNext(ctx); err != nil {
			writeErr(w, http.StatusBadGateway, "轮换设备失败", err)
			return
		}
	}
	if s.prefetch != nil {
		s.prefetch.ResetRateLimit()
	}
	s.saveDevice()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pool": s.pool.Status()})
}

func (s *App) handleDevicePoolRefill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "未启用设备池"})
		return
	}
	var req struct {
		Index *int `json:"index"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Index == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "需要 index"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := s.pool.Refill(ctx, *req.Index); err != nil {
		writeErr(w, http.StatusBadGateway, "补员失败", err)
		return
	}
	if s.prefetch != nil {
		s.prefetch.ResetRateLimit()
	}
	s.saveDevice()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pool": s.pool.Status()})
}

func (s *App) handleDevicePoolSize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "未启用设备池"})
		return
	}
	var req struct {
		Size int `json:"size"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}
	oldSize := s.pool.Size()
	if err := s.pool.Resize(req.Size); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if s.settings != nil {
		if err := s.settings.SetPoolSize(req.Size); err != nil {
			writeErr(w, http.StatusInternalServerError, "设备数量保存失败", err)
			return
		}
	}
	needsFill := req.Size > oldSize || len(s.pool.State().Slots) < req.Size
	if needsFill {
		s.pool.StartBackground(s.rootCtx)
	}
	resp := map[string]any{
		"ok":       true,
		"expanded": needsFill,
		"pool":     s.pool.Status(),
	}
	if s.settings != nil {
		resp["settings"] = s.settings.View()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *App) handleDevicePoolReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "未启用设备池"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := s.pool.Reset(ctx); err != nil {
		writeErr(w, http.StatusBadGateway, "重置设备池失败", err)
		return
	}
	if s.prefetch != nil {
		s.prefetch.ResetRateLimit()
	}
	s.saveDevice()
	s.pool.StartBackground(s.rootCtx)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pool": s.pool.Status()})
}
