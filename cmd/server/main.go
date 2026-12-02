package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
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

func main() {
	var (
		addr         = flag.String("addr", envOr("FQ_ADDR", ":8080"), "监听地址")
		bookID       = flag.String("book", "", "默认书籍 ID")
		fontPath     = flag.String("font-map", envOr("FQ_FONT_MAP", ""), "字体映射表 JSON 路径")
		timeout      = flag.Int("timeout", 20, "上游超时（秒）")
		accountFile  = flag.String("account-file", envOr("FQ_ACCOUNT_FILE", "data/account.json"), "番茄账号会话存储路径（含登录凭据）")
		settingsFile = flag.String("settings-file", envOr("FQ_SETTINGS_FILE", "data/settings.json"), "站点设置存储路径（含密码摘要与密钥）")
		pfWindow     = flag.Int("prefetch-window", envOrInt("FQ_PREFETCH_WINDOW", 3), "后台预取前后章数（0 表示关闭窗口预取）")
		pfWorkers    = flag.Int("prefetch-workers", envOrInt("FQ_PREFETCH_WORKERS", 2), "预取并发数")
		pfDelayMs    = flag.Int("prefetch-delay-ms", envOrInt("FQ_PREFETCH_DELAY_MS", 800), "两次取章之间的最小间隔毫秒")
		pfBatch      = flag.Int("prefetch-batch", envOrInt("FQ_PREFETCH_BATCH", 5), "单次批量请求最多取几章")
		deviceFile   = flag.String("device-file", envOr("FQ_DEVICE_FILE", "data/device.json"), "旧版单设备身份路径（仅用于迁移到设备池）")
		devicePool   = flag.String("device-pool", envOr("FQ_DEVICE_POOL", "data/device_pool.json"), "设备池保存路径（为空则退化为单设备模式）")
		poolSize     = flag.Int("pool-size", envOrInt("FQ_POOL_SIZE", pool.DefaultSize), "设备池槽位数")
		poolStrategy = flag.String("pool-strategy", envOr("FQ_POOL_STRATEGY", string(pool.StrategyRoundRobin)), "设备池调度策略：round-robin 或 sticky")
		signService  = flag.String("sign-service", envOr("FQ_SIGN_SERVICE", ""), "unidbg 签名服务地址，如 http://127.0.0.1:9999")
		novelService = flag.String("novel-service", envOr("FQ_NOVEL_SERVICE", ""), "unidbg 正文服务地址，默认复用 sign-service")
	)
	flag.Parse()

	logger := log.New(os.Stdout, "[fanqie] ", log.LstdFlags|log.Lmsgprefix)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1) 先加载站点设置（含持久化的签名渠道配置）
	settings := sitesettings.New(*settingsFile)
	if err := settings.Load(); err != nil {
		logger.Fatalf("站点设置加载失败: %v", err)
	}
	view := settings.View()
	logger.Printf("站点设置: 访问密码 %s，两步验证 %s，番茄账号绑定 %s",
		enabledText(view.Access.Enabled), enabledText(view.TwoFA.Enabled), view.Fanqie.Mode)

	// 2) 初始化客户端与设备池
	api := fqapi.New(fqapi.Options{Timeout: *timeout, Signer: signer.NewPureSigner()})
	defer api.Close()

	var devPool *pool.DevicePool
	if *devicePool != "" {
		effectivePoolSize := *poolSize
		if savedSize := settings.PoolSize(); savedSize > 0 {
			effectivePoolSize = savedSize
		}
		strategy := pool.ParseStrategy(*poolStrategy)
		devPool = api.NewDevicePool(*devicePool, effectivePoolSize, strategy, logger.Printf)
		if err := devPool.Load(); err != nil {
			logger.Printf("设备池读取失败（将重新注册）: %v", err)
		}
		if err := devPool.AdoptDeviceFile(*deviceFile); err != nil {
			logger.Printf("旧设备身份迁移失败: %v", err)
		}
		api.UsePool(devPool)
	} else if *deviceFile != "" {
		if st, err := pool.LoadDeviceFile(*deviceFile); err != nil {
			logger.Printf("设备身份读取失败（将重新注册）: %v", err)
		} else if st != nil {
			api.LoadDevice(st)
			logger.Printf("已复用设备身份: %s", st.DeviceID)
		}
	}

	// 3) 字体映射表与预取缓存
	dec := font.New()
	loaded, err := loadFontMap(dec, *fontPath)
	switch {
	case err == nil:
		logger.Printf("字体映射表已加载: %s (%d 条)", loaded, dec.Size())
	case *fontPath != "":
		logger.Fatalf("字体映射表加载失败: %v", err)
	default:
		logger.Printf("未找到字体映射表，PUA 字符将原样输出（可后续通过 /api/font/reload 加载）")
	}

	defaultBookID := firstNonEmpty(*bookID, os.Getenv("FQ_BOOK_ID"))
	if defaultBookID != "" {
		logger.Printf("默认书籍: %s", defaultBookID)
	}

	pf := prefetch.New(api, dec, prefetch.Options{
		Window:     *pfWindow,
		Workers:    *pfWorkers,
		Delay:      time.Duration(*pfDelayMs) * time.Millisecond,
		Batch:      *pfBatch,
		MaxEntries: 300,
		Logger:     logger.Printf,
	})
	defer pf.Close()
	windowLabel := "只取当前章"
	if *pfWindow > 0 {
		windowLabel = "前后 " + strconv.Itoa(*pfWindow) + " 章"
	}
	logger.Printf("正文缓存已启用：%s，%d 并发，%dms 间隔，批量 %d 章/请求", windowLabel, *pfWorkers, *pfDelayMs, *pfBatch)

	srv := &server{
		rootCtx:    ctx,
		api:        api,
		prefetch:   pf,
		web:        web.NewSession(time.Duration(*timeout) * time.Second),
		dec:        dec,
		bookID:     defaultBookID,
		logger:     logger,
		loginGuard: newLoginGuard(),
		deviceFile: *deviceFile,
		pool:       devPool,
		settings:   settings,
		fanqie:     account.NewManager(account.New(*accountFile), settings),
	}

	// 4) 应用签名渠道配置：优先使用站点设置里已保存的配置，其次回退命令行/环境变量。
	signCfg := settings.SignConfig()
	if signCfg.Mode == sitesettings.SignModePure && signCfg.ServiceURL == "" && *signService != "" {
		signCfg = sitesettings.Sign{
			Mode:       sitesettings.SignModeAuto,
			ServiceURL: *signService,
			NovelURL:   *novelService,
		}
	}
	reachable, healthErr := srv.applySignConfig(ctx, signCfg)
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

	if devPool != nil {
		go func() {
			initCtx, initCancel := context.WithTimeout(ctx, 90*time.Second)
			defer initCancel()
			if err := devPool.Ensure(initCtx); err != nil {
				logger.Printf("设备池初始化失败（首个请求会再试）: %v", err)
			} else {
				logger.Printf("设备池就绪：%s", devPool.Summary())
				srv.syncActiveDeviceToNovel()
			}
			devPool.StartBackground(ctx)
		}()
	}

	if srv.fanqie.Server() != nil {
		loadCtx, loadCancel := context.WithTimeout(ctx, 15*time.Second)
		if u := srv.fanqie.Server().Load(loadCtx); u != nil {
			logger.Printf("已恢复番茄账号: %s", u.Name)
		}
		loadCancel()
	}

	if err := srv.web.Warmup(ctx); err != nil {
		logger.Printf("网页会话预热失败: %v", err)
	} else {
		logger.Print("网页会话预热完成")
	}

	mux := http.NewServeMux()
	srv.routes(mux)

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           withCORS(logReq(srv.requireAccess(mux), logger)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Printf("服务启动: http://localhost%s", *addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("启动失败: %v", err)
		}
	}()

	<-ctx.Done()
	logger.Print("正在关闭…")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
