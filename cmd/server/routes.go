package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/local/fanqieweb/internal/font"
	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/account"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/prefetch"
	"github.com/local/fanqieweb/internal/fqapi/signer"
	"github.com/local/fanqieweb/internal/fqapi/web"
	"github.com/local/fanqieweb/internal/sitesettings"
)

type server struct {
	rootCtx  context.Context
	api      *fqapi.Client
	web      *web.Session
	fanqie   *account.Manager
	prefetch *prefetch.Cache
	dec      *font.Decoder
	bookID   string
	logger   *log.Logger

	pool *pool.DevicePool

	signMu         sync.RWMutex
	signMode       string
	signURL        string
	novelURL       string
	fallbackSigner *signer.FallbackSigner
	novel          *fqapi.NovelService

	settings      *sitesettings.Settings
	deviceFile    string
	loginGuard    *loginGuard
	pendingMu     sync.Mutex
	pendingSecret string
	pendingAt     time.Time
}

func (s *server) routes(mux *http.ServeMux) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		log.Fatalf("静态资源挂载失败: %v", err)
	}

	mux.HandleFunc("/home", s.handleHomePage)
	mux.HandleFunc("/search", s.handleSearchPage)
	mux.HandleFunc("/reader", s.handleReaderPage)
	mux.HandleFunc("/login", s.handleLoginPage)
	mux.HandleFunc("/usage", s.handleUsagePage)

	mux.HandleFunc("/api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("/api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/settings/access", s.handleSettingsAccess)
	mux.HandleFunc("/api/settings/2fa/start", s.handleSettings2FAStart)
	mux.HandleFunc("/api/settings/2fa/enable", s.handleSettings2FAEnable)
	mux.HandleFunc("/api/settings/2fa/disable", s.handleSettings2FADisable)
	mux.HandleFunc("/api/settings/fanqie", s.handleSettingsFanqie)
	mux.HandleFunc("/api/settings/sign", s.handleSettingsSign)

	fileServer := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			s.handleHomePage(w, r)
			return
		}
		fileServer.ServeHTTP(w, r)
	})

	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/search", s.handleSearch)
	mux.HandleFunc("/api/home", s.handleHome)
	mux.HandleFunc("/api/rank", s.handleRank)
	mux.HandleFunc("/api/rank/peak", s.handlePeakRank)
	mux.HandleFunc("/api/rank/categories", s.handleRank)
	mux.HandleFunc("/api/recent", s.handleRecent)
	mux.HandleFunc("/api/web/attach", s.handleWebAttach)
	mux.HandleFunc("/api/web/status", s.handleWebStatus)

	mux.HandleFunc("/api/account", s.handleAccount)
	mux.HandleFunc("/api/account/qr", s.handleQRLogin)
	mux.HandleFunc("/api/account/qr/poll", s.handleQRPoll)
	mux.HandleFunc("/api/account/cookie", s.handleCookieLogin)
	mux.HandleFunc("/api/account/logout", s.handleLogout)
	mux.HandleFunc("/api/account/shelf", s.handleShelf)
	mux.HandleFunc("/api/account/shelf/book", s.handleShelfBook)
	mux.HandleFunc("/api/account/history", s.handleHistory)
	mux.HandleFunc("/api/account/progress", s.handleProgress)
	mux.HandleFunc("/api/book/", s.handleBook)
	mux.HandleFunc("/api/chapter/", s.handleChapter)
	mux.HandleFunc("/api/device", s.handleDevice)
	mux.HandleFunc("/api/device/pool", s.handleDevicePool)
	mux.HandleFunc("/api/device/pool/size", s.handleDevicePoolSize)
	mux.HandleFunc("/api/device/pool/rotate", s.handleDevicePoolRotate)
	mux.HandleFunc("/api/device/pool/refill", s.handleDevicePoolRefill)
	mux.HandleFunc("/api/device/pool/reset", s.handleDevicePoolReset)
	mux.HandleFunc("/api/sign/status", s.handleSignStatus)
	mux.HandleFunc("/api/font/reload", s.handleFontReload)
	mux.HandleFunc("/api/prefetch", s.handlePrefetch)
	mux.HandleFunc("/api/prefetch/status", s.handlePrefetchStatus)
}

func loadFontMap(dec *font.Decoder, preferred string) (string, error) {
	return dec.AutoLoad(preferred, "data/font_map.json", "/app/data/font_map.json", "/app/defaults/font_map.json")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string, err error) {
	body := map[string]string{"error": msg}
	if err != nil {
		body["detail"] = err.Error()
	}
	writeJSON(w, status, body)
}

func envOrInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func enabledText(v bool) string {
	if v {
		return "已开启"
	}
	return "未开启"
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func logReq(next http.Handler, logger *log.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		logger.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
