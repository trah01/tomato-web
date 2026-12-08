package webapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/local/fanqieweb/internal/appupdate"
	"github.com/local/fanqieweb/internal/font"
	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/account"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/prefetch"
	"github.com/local/fanqieweb/internal/fqapi/signer"
	"github.com/local/fanqieweb/internal/fqapi/web"
	"github.com/local/fanqieweb/internal/sitesettings"
	"github.com/local/fanqieweb/internal/webassets"
)

// Config 定义 Web 服务和桌面内嵌服务共享的运行参数。
type Config struct {
	BookID         string
	DataDir        string
	FontPath       string
	Timeout        int
	AccountFile    string
	SettingsFile   string
	PrefetchWindow int
	PrefetchWorker int
	PrefetchDelay  time.Duration
	PrefetchBatch  int
	DeviceFile     string
	DevicePool     string
	PoolSize       int
	PoolStrategy   string
	SignService    string
	NovelService   string

	Desktop  bool
	Version  string
	Logger   *log.Logger
	OpenURL  func(string) error
	QuitFunc func()
	Window   WindowController
}

// App 封装完整的番茄阅读器 HTTP 服务，可由 cmd/server 或 Wails 桌面端复用。
type App struct {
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
	dataDir       string
	deviceFile    string
	loginGuard    *loginGuard
	pendingMu     sync.Mutex
	pendingSecret string
	pendingAt     time.Time

	desktop bool
	updater *appupdate.Manager
	openURL func(string) error
	window  WindowController
}

// New 初始化核心状态（设置、设备池、字体映射、预取队列与更新器）。
func New(ctx context.Context, cfg Config) (*App, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20
	}
	if cfg.PrefetchWorker <= 0 {
		cfg.PrefetchWorker = 1
	}
	if cfg.PrefetchDelay <= 0 {
		cfg.PrefetchDelay = 1200 * time.Millisecond
	}
	if cfg.PrefetchBatch <= 0 {
		cfg.PrefetchBatch = 15
	}
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = pool.DefaultSize
	}
	if cfg.PoolStrategy == "" {
		cfg.PoolStrategy = string(pool.StrategyRoundRobin)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.New(os.Stdout, "[fanqie] ", log.LstdFlags|log.Lmsgprefix)
	}

	if cfg.DataDir != "" {
		if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
			return nil, fmt.Errorf("创建数据目录失败: %w", err)
		}
		if cfg.AccountFile == "" {
			cfg.AccountFile = filepath.Join(cfg.DataDir, "account.json")
		}
		if cfg.SettingsFile == "" {
			cfg.SettingsFile = filepath.Join(cfg.DataDir, "settings.json")
		}
		if cfg.DeviceFile == "" {
			cfg.DeviceFile = filepath.Join(cfg.DataDir, "device.json")
		}
		if cfg.DevicePool == "" {
			cfg.DevicePool = filepath.Join(cfg.DataDir, "device_pool.json")
		}
	}

	// 1) 加载站点设置（桌面端单用户运行，固定将番茄账号凭据持久化至本地数据目录）
	settings := sitesettings.New(cfg.SettingsFile)
	if err := settings.Load(); err != nil {
		return nil, fmt.Errorf("站点设置加载失败: %w", err)
	}
	if cfg.Desktop && settings.FanqieMode() != sitesettings.ModeServer {
		_ = settings.SetFanqieMode(sitesettings.ModeServer)
	}
	view := settings.View()
	logger.Printf("站点设置: 访问密码 %s，两步验证 %s，番茄账号绑定 %s",
		enabledText(view.Access.Enabled), enabledText(view.TwoFA.Enabled), view.Fanqie.Mode)

	// 2) 初始化客户端与设备池
	api := fqapi.New(fqapi.Options{Timeout: cfg.Timeout, Signer: signer.NewPureSigner()})

	var devPool *pool.DevicePool
	if cfg.DevicePool != "" {
		effectivePoolSize := cfg.PoolSize
		if savedSize := settings.PoolSize(); savedSize > 0 {
			effectivePoolSize = savedSize
		}
		strategy := pool.ParseStrategy(cfg.PoolStrategy)
		devPool = api.NewDevicePool(cfg.DevicePool, effectivePoolSize, strategy, logger.Printf)
		if err := devPool.Load(); err != nil {
			logger.Printf("设备池读取失败（将重新注册）: %v", err)
		}
		if err := devPool.AdoptDeviceFile(cfg.DeviceFile); err != nil {
			logger.Printf("旧设备身份迁移失败: %v", err)
		}
		api.UsePool(devPool)
	} else if cfg.DeviceFile != "" {
		if st, err := pool.LoadDeviceFile(cfg.DeviceFile); err != nil {
			logger.Printf("设备身份读取失败（将重新注册）: %v", err)
		} else if st != nil {
			api.LoadDevice(st)
			logger.Printf("已复用设备身份: %s", st.DeviceID)
		}
	}

	// 3) 加载字体映射表（优先磁盘，缺失时自动回退内置默认表）
	dec := font.New()
	loaded, err := loadFontMap(dec, cfg.FontPath, cfg.DataDir)
	switch {
	case err == nil:
		logger.Printf("字体映射表已加载: %s (%d 条)", loaded, dec.Size())
	case cfg.FontPath != "":
		api.Close()
		return nil, fmt.Errorf("字体映射表加载失败: %w", err)
	default:
		logger.Printf("未找到字体映射表，PUA 字符将原样输出（可后续通过 /api/font/reload 加载）")
	}

	if cfg.BookID != "" {
		logger.Printf("默认书籍: %s", cfg.BookID)
	}

	pf := prefetch.New(api, dec, prefetch.Options{
		Window:     cfg.PrefetchWindow,
		Workers:    cfg.PrefetchWorker,
		Delay:      cfg.PrefetchDelay,
		Batch:      cfg.PrefetchBatch,
		MaxEntries: 300,
		Logger:     logger.Printf,
	})
	windowLabel := "只取当前章"
	if cfg.PrefetchWindow > 0 {
		windowLabel = "前后 " + strconv.Itoa(cfg.PrefetchWindow) + " 章"
	}
	logger.Printf("正文缓存已启用：%s，%d 并发，%dms 间隔，批量 %d 章/请求",
		windowLabel, cfg.PrefetchWorker, cfg.PrefetchDelay.Milliseconds(), cfg.PrefetchBatch)

	app := &App{
		rootCtx:    ctx,
		api:        api,
		prefetch:   pf,
		web:        web.NewSession(time.Duration(cfg.Timeout) * time.Second),
		dec:        dec,
		bookID:     cfg.BookID,
		logger:     logger,
		loginGuard: newLoginGuard(),
		dataDir:    cfg.DataDir,
		deviceFile: cfg.DeviceFile,
		pool:       devPool,
		settings:   settings,
		fanqie:     account.NewManager(account.New(cfg.AccountFile), settings),
		desktop:    cfg.Desktop,
		updater: appupdate.NewManager(appupdate.ManagerOptions{
			Version:  firstNonEmpty(cfg.Version, appupdate.Version),
			Desktop:  cfg.Desktop,
			QuitFunc: cfg.QuitFunc,
		}),
		openURL: cfg.OpenURL,
		window:  cfg.Window,
	}
	if u := app.fanqie.Server().RestoreSaved(); u != nil {
		logger.Printf("已从本地会话恢复番茄账号: %s", u.Name)
	}

	// 4) 应用签名渠道配置
	signCfg := settings.SignConfig()
	if signCfg.Mode == sitesettings.SignModePure && signCfg.ServiceURL == "" && cfg.SignService != "" {
		signCfg = sitesettings.Sign{
			Mode:       sitesettings.SignModeAuto,
			ServiceURL: cfg.SignService,
			NovelURL:   cfg.NovelService,
		}
	}
	reachable, healthErr := app.applySignConfig(ctx, signCfg)
	switch signCfg.Mode {
	case sitesettings.SignModeAuto, sitesettings.SignModeUnidbg:
		if reachable {
			logger.Printf("签名渠道已启用: %s（%s）", signCfg.Mode, signCfg.ServiceURL)
		} else {
			logger.Printf("签名渠道 %s 暂未就绪（%v），冷却后将自动探测恢复", signCfg.Mode, healthErr)
		}
	default:
		logger.Printf("签名渠道: pure（本地纯算）")
	}

	return app, nil
}

// StartBackground 启动设备池初始化、账号恢复与网页会话预热。
// asyncWarmup 为 true 时把账号恢复与网页会话预热放入后台，避免阻塞桌面窗口首帧打开。
func (s *App) StartBackground(ctx context.Context, asyncWarmup bool) {
	if s.pool != nil {
		go func() {
			initCtx, initCancel := context.WithTimeout(ctx, 90*time.Second)
			defer initCancel()
			if err := s.pool.Ensure(initCtx); err != nil {
				s.logger.Printf("设备池初始化失败（首个请求会再试）: %v", err)
			} else {
				s.logger.Printf("设备池就绪：%s", s.pool.Summary())
				s.syncActiveDeviceToNovel()
			}
			s.pool.StartBackground(ctx)
		}()
	}

	warmup := func() {
		if s.fanqie.Server() != nil {
			loadCtx, loadCancel := context.WithTimeout(ctx, 15*time.Second)
			if u := s.fanqie.Server().Load(loadCtx); u != nil {
				s.logger.Printf("已恢复番茄账号: %s", u.Name)
			}
			loadCancel()
		}
		if err := s.web.Warmup(ctx); err != nil {
			s.logger.Printf("网页会话预热失败: %v", err)
		} else {
			s.logger.Print("网页会话预热完成")
		}
	}

	if asyncWarmup {
		go warmup()
	} else {
		warmup()
	}
}

// Handler 返回完整装配好中间件的 HTTP Handler。
func (s *App) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)
	return withCORS(logReq(s.requireAccess(mux), s.logger))
}

// Close 释放预取队列与上游连接池。
func (s *App) Close() {
	if s.prefetch != nil {
		s.prefetch.Close()
	}
	if s.api != nil {
		s.api.Close()
	}
}

func (s *App) routes(mux *http.ServeMux) {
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

	mux.HandleFunc("/api/app/info", s.handleAppInfo)
	mux.HandleFunc("/api/app/update/check", s.handleUpdateCheck)
	mux.HandleFunc("/api/app/update/install", s.handleUpdateInstall)
	mux.HandleFunc("/api/app/update/status", s.handleUpdateStatus)
	mux.HandleFunc("/api/app/open-url", s.handleOpenURL)
	mux.HandleFunc("/api/app/window", s.handleWindow)

	fileServer := http.FileServer(http.FS(webassets.StaticFS()))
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
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-FQ-Cookie")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func logReq(next http.Handler, logger *log.Logger) http.Handler {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		logger.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
