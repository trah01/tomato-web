package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/local/fanqieweb/internal/appupdate"
	"github.com/local/fanqieweb/internal/webapp"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const desktopDirName = "TomatoReader"

// desktopRuntime 持有 Wails 窗口运行期上下文，供 webapp 回调窗口控制、外部浏览器打开与退出应用。
type desktopRuntime struct {
	mu              sync.RWMutex
	ctx             context.Context
	frameless       bool
	targetFS        bool
	fsTransitionAt  time.Time
	targetMax       bool
	maxTransitionAt time.Time
}

func (r *desktopRuntime) SetContext(ctx context.Context) {
	r.mu.Lock()
	r.ctx = ctx
	r.mu.Unlock()
}

func (r *desktopRuntime) context() context.Context {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.ctx
}

func (r *desktopRuntime) Frameless() bool {
	return r.frameless
}

func (r *desktopRuntime) IsFullscreen() bool {
	ctx := r.context()
	if ctx == nil {
		return false
	}
	r.mu.RLock()
	target, at := r.targetFS, r.fsTransitionAt
	r.mu.RUnlock()
	if time.Since(at) < 700*time.Millisecond {
		return target
	}
	return wailsruntime.WindowIsFullscreen(ctx)
}

func (r *desktopRuntime) SetFullscreen(on bool) bool {
	ctx := r.context()
	if ctx == nil {
		return false
	}
	cur := r.IsFullscreen()
	r.mu.Lock()
	r.targetFS = on
	r.fsTransitionAt = time.Now()
	r.mu.Unlock()
	if on && !cur {
		wailsruntime.WindowFullscreen(ctx)
	} else if !on && cur {
		wailsruntime.WindowUnfullscreen(ctx)
	}
	return on
}

func (r *desktopRuntime) ToggleFullscreen() bool {
	return r.SetFullscreen(!r.IsFullscreen())
}

func (r *desktopRuntime) IsMaximised() bool {
	ctx := r.context()
	if ctx == nil {
		return false
	}
	r.mu.RLock()
	target, at := r.targetMax, r.maxTransitionAt
	r.mu.RUnlock()
	if time.Since(at) < 400*time.Millisecond {
		return target
	}
	return wailsruntime.WindowIsMaximised(ctx)
}

func (r *desktopRuntime) ToggleMaximise() bool {
	ctx := r.context()
	if ctx == nil {
		return false
	}
	if r.IsFullscreen() {
		r.SetFullscreen(false)
		return false
	}
	next := !r.IsMaximised()
	r.mu.Lock()
	r.targetMax = next
	r.maxTransitionAt = time.Now()
	r.mu.Unlock()
	wailsruntime.WindowToggleMaximise(ctx)
	return next
}

func (r *desktopRuntime) Minimise() {
	if ctx := r.context(); ctx != nil {
		wailsruntime.WindowMinimise(ctx)
	}
}

func (r *desktopRuntime) CloseWindow() {
	r.Quit()
}

func (r *desktopRuntime) SetDarkTheme(dark bool) {
	ctx := r.context()
	if ctx == nil {
		return
	}
	if dark {
		wailsruntime.WindowSetDarkTheme(ctx)
	} else {
		wailsruntime.WindowSetLightTheme(ctx)
	}
}

func (r *desktopRuntime) SetBackground(red, green, blue uint8) {
	if ctx := r.context(); ctx != nil {
		wailsruntime.WindowSetBackgroundColour(ctx, red, green, blue, 255)
	}
}

func (r *desktopRuntime) OpenURL(target string) error {
	ctx := r.context()
	if ctx == nil {
		return errors.New("桌面窗口尚未就绪")
	}
	wailsruntime.BrowserOpenURL(ctx, target)
	return nil
}

func (r *desktopRuntime) Quit() {
	if ctx := r.context(); ctx != nil {
		wailsruntime.Quit(ctx)
		return
	}
	os.Exit(0)
}

// localBridge 在 127.0.0.1 随机端口运行内嵌 Web 服务，并通过反向代理接入 Wails AssetServer。
type localBridge struct {
	app      *webapp.App
	httpSrv  *http.Server
	listener net.Listener
	target   *url.URL
	logger   *log.Logger
}

func startLocalBridge(ctx context.Context, logger *log.Logger, rt *desktopRuntime) (*localBridge, error) {
	dataDir, err := resolveDataDir()
	if err != nil {
		return nil, fmt.Errorf("无法确定应用数据目录: %w", err)
	}

	app, err := webapp.New(ctx, webapp.Config{
		DataDir:        dataDir,
		Timeout:        20,
		PrefetchWindow: 5,
		PrefetchWorker: 1,
		PrefetchDelay:  1200 * time.Millisecond,
		PrefetchBatch:  15,
		SignService:    os.Getenv("FQ_SIGN_SERVICE"),
		NovelService:   os.Getenv("FQ_NOVEL_SERVICE"),
		Desktop:        true,
		Version:        appupdate.Version,
		Logger:         logger,
		OpenURL:        rt.OpenURL,
		QuitFunc:       rt.Quit,
		Window:         rt,
	})
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		app.Close()
		return nil, fmt.Errorf("监听本地回环端口失败: %w", err)
	}

	target, err := url.Parse("http://" + ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		app.Close()
		return nil, err
	}

	httpSrv := &http.Server{
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("本地回环服务异常退出: %v", err)
		}
	}()

	logger.Printf("桌面内嵌服务已启动（数据目录: %s，本地地址: %s）", dataDir, target.String())
	return &localBridge{
		app:      app,
		httpSrv:  httpSrv,
		listener: ln,
		target:   target,
		logger:   logger,
	}, nil
}

func (b *localBridge) StartBackground(ctx context.Context) {
	b.app.StartBackground(ctx, true)
}

func (b *localBridge) ReverseProxy() http.Handler {
	return newReverseProxy(b.target, nil, b.logger)
}

func (b *localBridge) Shutdown(ctx context.Context) {
	if b.httpSrv != nil {
		_ = b.httpSrv.Shutdown(ctx)
	}
	if b.app != nil {
		b.app.Close()
	}
}

func newReverseProxy(target *url.URL, transport http.RoundTripper, logger *log.Logger) http.Handler {
	proxy := httputil.NewSingleHostReverseProxy(target)
	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = target.Host
		// 禁用上游压缩，确保 Wails 在处理根页面 HTML 注入时拿到明文 UTF-8。
		req.Header.Del("Accept-Encoding")
	}
	if transport != nil {
		proxy.Transport = transport
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if logger != nil {
			logger.Printf("反向代理请求失败 %s %s: %v", r.Method, r.URL.Path, err)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"本地服务暂不可用"}`))
	}
	return proxy
}

func resolveDataDir() (string, error) {
	if custom := os.Getenv("FQ_DATA_DIR"); custom != "" {
		return custom, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, desktopDirName), nil
}
