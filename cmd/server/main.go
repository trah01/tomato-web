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
		pfWindow     = flag.Int("prefetch-window", envOrInt("FQ_PREFETCH_WINDOW", 0), "后台预取前后章数（0 表示只取当前章）")
		pfWorkers    = flag.Int("prefetch-workers", envOrInt("FQ_PREFETCH_WORKERS", 1), "预取并发数")
		pfDelayMs    = flag.Int("prefetch-delay-ms", envOrInt("FQ_PREFETCH_DELAY_MS", 1500), "两次取章之间的最小间隔毫秒")
		pfBatch      = flag.Int("prefetch-batch", envOrInt("FQ_PREFETCH_BATCH", 3), "单次批量请求最多取几章")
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

	// 1) 签名链路：配置了 unidbg 服务时始终挂入熔断保底链。
	// 启动时未就绪只打开熔断器（立刻走纯算不阻塞），等侧车启动后自动半开探测恢复。
	pureSigner := signer.NewPureSigner()
	var activeSigner signer.Signer = pureSigner
	var fallbackSigner *signer.FallbackSigner
	if *signService != "" {
		rs := signer.NewRemoteSigner(*signService, 15*time.Second)
		hctx, hcancel := context.WithTimeout(ctx, 4*time.Second)
		if err := rs.Health(hctx); err != nil {
			rs.Breaker().TripOpen("启动探活失败: " + err.Error())
			logger.Printf("签名服务暂未就绪（%v），已先回退纯算，冷却后自动探测恢复", err)
		} else {
			logger.Printf("签名服务已连接: %s（优先 unidbg，异常自动熔断回退纯算）", *signService)
		}
		hcancel()
		fallbackSigner = &signer.FallbackSigner{Primary: rs, Fallback: pureSigner}
		activeSigner = fallbackSigner
	}
	api := fqapi.New(fqapi.Options{Timeout: *timeout, Signer: activeSigner})
	defer api.Close()

	// 2) 正文服务通道（同样内置熔断器，未就绪时自动跳过并在恢复后接管）
	var novel *fqapi.NovelService
	novelAddr := firstNonEmpty(*novelService, *signService)
	if novelAddr != "" {
		novel = fqapi.NewNovelService(novelAddr, 45*time.Second)
		if fallbackSigner != nil && !fallbackSigner.PrimaryAvailable() && *novelService == "" {
			novel.Breaker().TripOpen("启动探活失败，等待冷却恢复")
		}
	}

	// 3) 设备池：支持 round-robin / sticky 调度、内存密钥缓存、自动补员与异常切换。
	var devPool *pool.DevicePool
	if *devicePool != "" {
		strategy := pool.ParseStrategy(*poolStrategy)
		devPool = api.NewDevicePool(*devicePool, *poolSize, strategy, logger.Printf)
		if err := devPool.Load(); err != nil {
			logger.Printf("设备池读取失败（将重新注册）: %v", err)
		}
		if err := devPool.AdoptDeviceFile(*deviceFile); err != nil {
			logger.Printf("旧设备身份迁移失败: %v", err)
		}
		api.UsePool(devPool)

		if novel != nil {
			devPool.SetOnSwitch(func(st *pool.DeviceState) {
				syncCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				err := novel.UpdateDevice(syncCtx, fqapi.SignerDevice{
					DeviceID:    st.DeviceID,
					InstallID:   st.InstallID,
					CDID:        st.CDID,
					DeviceBrand: st.Brand,
					DeviceType:  st.Model,
					OSVersion:   st.OSVersion,
					Resolution:  st.Resolution,
					DPI:         st.DPI,
				})
				if err != nil {
					logger.Printf("同步设备到签名服务失败: %v", err)
					return
				}
				logger.Printf("已把设备 %s 同步到签名服务", st.DeviceID)
			})
		}

		go func() {
			initCtx, initCancel := context.WithTimeout(ctx, 90*time.Second)
			defer initCancel()
			if err := devPool.Ensure(initCtx); err != nil {
				logger.Printf("设备池初始化失败（首个请求会再试）: %v", err)
			} else {
				logger.Printf("设备池就绪：%s", devPool.Summary())
			}
			devPool.StartBackground(ctx)
		}()
	} else if *deviceFile != "" {
		if st, err := pool.LoadDeviceFile(*deviceFile); err != nil {
			logger.Printf("设备身份读取失败（将重新注册）: %v", err)
		} else if st != nil {
			api.LoadDevice(st)
			logger.Printf("已复用设备身份: %s", st.DeviceID)
		}
	}

	// 4) 字体映射表与预取缓存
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
	if novel != nil {
		pf.SetNovel(novel)
		logger.Printf("正文通道: 优先 unidbg 正文服务（%s），异常自动熔断回退纯算/网页", novelAddr)
	}
	windowLabel := "只取当前章"
	if *pfWindow > 0 {
		windowLabel = "前后 " + strconv.Itoa(*pfWindow) + " 章"
	}
	logger.Printf("正文缓存已启用：%s，%d 并发，%dms 间隔，批量 %d 章/请求", windowLabel, *pfWorkers, *pfDelayMs, *pfBatch)

	// 5) 站点设置与账号管理
	settings := sitesettings.New(*settingsFile)
	if err := settings.Load(); err != nil {
		logger.Fatalf("站点设置加载失败: %v", err)
	}
	view := settings.View()
	logger.Printf("站点设置: 访问密码 %s，两步验证 %s，番茄账号绑定 %s",
		enabledText(view.Access.Enabled), enabledText(view.TwoFA.Enabled), view.Fanqie.Mode)

	srv := &server{
		rootCtx:        ctx,
		api:            api,
		prefetch:       pf,
		web:            web.NewSession(time.Duration(*timeout) * time.Second),
		dec:            dec,
		bookID:         defaultBookID,
		logger:         logger,
		loginGuard:     newLoginGuard(),
		deviceFile:     *deviceFile,
		pool:           devPool,
		signURL:        *signService,
		fallbackSigner: fallbackSigner,
		novel:          novel,
		settings:       settings,
		fanqie:         account.NewManager(account.New(*accountFile), settings),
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
