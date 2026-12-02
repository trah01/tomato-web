package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

func (s *server) handleDevicePool(w http.ResponseWriter, r *http.Request) {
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

func (s *server) handleDevicePoolRotate(w http.ResponseWriter, r *http.Request) {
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
		// 手动轮换：平滑切到下一台健康设备，不误把当前健康设备记为失败/dead。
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

func (s *server) handleDevicePoolRefill(w http.ResponseWriter, r *http.Request) {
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

func (s *server) handleDevicePoolReset(w http.ResponseWriter, r *http.Request) {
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
