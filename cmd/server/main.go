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

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/webapp"
)

func main() {
	var (
		addr         = flag.String("addr", envOr("FQ_ADDR", ":8080"), "监听地址")
		bookID       = flag.String("book", "", "默认书籍 ID")
		fontPath     = flag.String("font-map", envOr("FQ_FONT_MAP", ""), "字体映射表 JSON 路径")
		timeout      = flag.Int("timeout", 20, "上游超时（秒）")
		accountFile  = flag.String("account-file", envOr("FQ_ACCOUNT_FILE", "data/account.json"), "番茄账号会话存储路径（含登录凭据）")
		settingsFile = flag.String("settings-file", envOr("FQ_SETTINGS_FILE", "data/settings.json"), "站点设置存储路径（含密码摘要与密钥）")
		pfWindow     = flag.Int("prefetch-window", envOrInt("FQ_PREFETCH_WINDOW", 5), "后台预取前后章数（0 表示关闭窗口预取）")
		pfWorkers    = flag.Int("prefetch-workers", envOrInt("FQ_PREFETCH_WORKERS", 1), "预取并发数（默认 1 串行防风控）")
		pfDelayMs    = flag.Int("prefetch-delay-ms", envOrInt("FQ_PREFETCH_DELAY_MS", 1200), "两次取章之间的最小间隔毫秒")
		pfBatch      = flag.Int("prefetch-batch", envOrInt("FQ_PREFETCH_BATCH", 15), "单次批量请求最多取几章")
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

	defaultBookID := *bookID
	if defaultBookID == "" {
		defaultBookID = os.Getenv("FQ_BOOK_ID")
	}

	app, err := webapp.New(ctx, webapp.Config{
		BookID:         defaultBookID,
		FontPath:       *fontPath,
		Timeout:        *timeout,
		AccountFile:    *accountFile,
		SettingsFile:   *settingsFile,
		PrefetchWindow: *pfWindow,
		PrefetchWorker: *pfWorkers,
		PrefetchDelay:  time.Duration(*pfDelayMs) * time.Millisecond,
		PrefetchBatch:  *pfBatch,
		DeviceFile:     *deviceFile,
		DevicePool:     *devicePool,
		PoolSize:       *poolSize,
		PoolStrategy:   *poolStrategy,
		SignService:    *signService,
		NovelService:   *novelService,
		Logger:         logger,
	})
	if err != nil {
		logger.Fatalf("初始化失败: %v", err)
	}
	defer app.Close()

	app.StartBackground(ctx, false)

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           app.Handler(),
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
