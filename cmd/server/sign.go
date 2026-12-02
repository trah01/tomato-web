package main

import (
	"net/http"
)

// handleSignStatus 返回当前签名方式（排查用）。
//
//	GET /api/sign/status
//
// 纯算始终可用；配置了 unidbg 签名服务时，签名优先走服务、失败自动退回纯算。
func (s *server) handleSignStatus(w http.ResponseWriter, r *http.Request) {
	mode := "pure"
	if s.signConnected {
		mode = "unidbg"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":           mode,
		"pure":           true,
		"unidbg":         s.signConnected,
		"serviceURL":     s.signURL,
		"novelService":   s.novel != nil,
		"fallbackToPure": s.signConnected,
		"labels": map[string]string{
			"pure":   "纯算签名（本地计算，无需 Java 服务）",
			"unidbg": "unidbg 签名服务（模拟 libmetasec_ml.so，签名齐全）",
		},
	})
}
