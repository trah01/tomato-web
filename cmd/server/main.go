package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/local/fanqieweb/internal/font"
	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/sitesettings"
)

//go:embed all:static
var staticFS embed.FS

type server struct {
	api      *fqapi.Client
	web      *fqapi.WebSession
	fanqie   *fanqieAccounts
	prefetch *fqapi.PrefetchCache
	dec      *font.Decoder
	bookID   string
	logger   *log.Logger

	// 设备池：多台匿名设备轮换，403/风控时换设备重试
	pool *fqapi.DevicePool

	// unidbg 签名/正文服务（可选）：连上后正文优先走它，签名也更完整
	signURL       string
	signConnected bool
	novel         *fqapi.NovelService

	// 站点设置（访问密码、两步验证、番茄账号绑定方式）
	settings      *sitesettings.Settings
	deviceFile    string
	loginGuard    *loginGuard
	pendingMu     sync.Mutex
	pendingSecret string
	pendingAt     time.Time
}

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
		poolSize     = flag.Int("pool-size", envOrInt("FQ_POOL_SIZE", fqapi.DefaultPoolSize), "设备池槽位数")
		signService  = flag.String("sign-service", envOr("FQ_SIGN_SERVICE", ""), "unidbg 签名服务地址，如 http://127.0.0.1:9999")
		novelService = flag.String("novel-service", envOr("FQ_NOVEL_SERVICE", ""), "unidbg 正文服务地址，默认复用 sign-service")
	)
	flag.Parse()

	logger := log.New(os.Stdout, "[fanqie] ", log.LstdFlags|log.Lmsgprefix)

	// 两条签名路：本地纯算 与 unidbg 签名服务，互为保底。
	//
	// 纯算只覆盖 x-argus / x-ladon / x-khronos / x-ss-stub，缺 libmetasec_ml.so
	// 产出的 x-helios / x-medusa，命中风控的概率更高。配置了签名服务就优先用它，
	// 服务不可达或没给出签名时自动退回纯算。
	pureSigner := fqapi.NewPureSigner()
	signer := fqapi.Signer(pureSigner)
	var remoteSigner *fqapi.RemoteSigner
	if *signService != "" {
		rs := fqapi.NewRemoteSigner(*signService, 30*time.Second)
		hctx, hcancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := rs.Health(hctx); err != nil {
			logger.Printf("签名服务不可用（%v），继续只用纯算", err)
		} else {
			remoteSigner = rs
			signer = &fqapi.FallbackSigner{Primary: rs, Fallback: pureSigner}
			logger.Printf("签名服务已连接: %s（签名优先走 unidbg，失败自动回退纯算）", *signService)
		}
		hcancel()
	}
	api := fqapi.New(fqapi.Options{Timeout: *timeout, Signer: signer})

	// 正文服务：整章由侧车完成取数、解密与去混淆，是纯算通道被风控时的替代。
	var novel *fqapi.NovelService
	novelAddr := firstNonEmpty(*novelService, *signService)
	if novelAddr != "" && (remoteSigner != nil || *novelService != "") {
		novel = fqapi.NewNovelService(novelAddr, 90*time.Second)
	}

	// 设备池：复用已注册的设备身份，池子为空时注册第一台。
	//
	// 单设备时代只存 data/device.json，这里把它迁移成池子的第一个槽，
	// 避免升级后重新注册、丢掉已有设备。
	var pool *fqapi.DevicePool
	if *devicePool != "" {
		pool = fqapi.NewDevicePool(api, *devicePool, *poolSize)
		pool.SetLogger(logger.Printf)
		if err := pool.Load(); err != nil {
			logger.Printf("设备池读取失败（将重新注册）: %v", err)
		}
		if err := pool.AdoptDeviceFile(*deviceFile); err != nil {
			logger.Printf("旧设备身份迁移失败: %v", err)
		}
		api.UsePool(pool)

		// 设备池真的换了设备时，把新身份推给签名服务，让它一起换。
		if novel != nil {
			pool.SetOnSwitch(func(st *fqapi.DeviceState) {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				err := novel.UpdateDevice(ctx, fqapi.SignerDevice{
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

		// 注册要联网，放到后台：注册慢或失败不该拖住服务启动。
		// 首个取正文请求会通过 bootstrapPoolDevice 再补一次。
		go func() {
			initCtx, initCancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer initCancel()
			if err := pool.Ensure(initCtx); err != nil {
				logger.Printf("设备池初始化失败（首个请求会再试）: %v", err)
				return
			}
			logger.Printf("设备池就绪：%s", pool.Summary())
			// 其余槽位错峰注册（10s / 30s），避免批量注册本身触发风控。
			pool.Fill(context.Background())
		}()
	} else if *deviceFile != "" {
		// 未启用设备池：保留旧的单设备行为。
		if st, err := fqapi.LoadDeviceFile(*deviceFile); err != nil {
			logger.Printf("设备身份读取失败（将重新注册）: %v", err)
		} else if st != nil {
			api.LoadDevice(st)
			logger.Printf("已复用设备身份: %s", st.DeviceID)
		}
	}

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

	if bid := firstNonEmpty(*bookID, os.Getenv("FQ_BOOK_ID")); bid != "" {
		logger.Printf("默认书籍: %s", bid)
	}

	pf := fqapi.NewPrefetchCache(api, dec, fqapi.PrefetchOptions{
		Window:     *pfWindow,
		Workers:    *pfWorkers,
		Delay:      time.Duration(*pfDelayMs) * time.Millisecond,
		Batch:      *pfBatch,
		MaxEntries: 300,
		Logger:     logger.Printf,
	})
	if novel != nil {
		pf.SetNovel(novel)
		logger.Printf("正文通道: 优先 unidbg 正文服务（%s），失败回退纯算", novelAddr)
	}
	windowLabel := "只取当前章"
	if *pfWindow > 0 {
		windowLabel = "前后 " + strconv.Itoa(*pfWindow) + " 章"
	}
	logger.Printf("正文缓存已启用：%s，%d 并发，%dms 间隔，批量 %d 章/请求", windowLabel, *pfWorkers, *pfDelayMs, *pfBatch)

	srv := &server{
		api:        api,
		prefetch:   pf,
		web:        fqapi.NewWebSession(time.Duration(*timeout) * time.Second),
		dec:        dec,
		bookID:     firstNonEmpty(*bookID, os.Getenv("FQ_BOOK_ID")),
		logger:     logger,
		loginGuard: newLoginGuard(),
		deviceFile: *deviceFile,
		pool:       pool,
		signURL:    *signService,
		novel:      novel,
	}
	if remoteSigner != nil {
		srv.signConnected = true
	}

	// 站点设置：访问密码、两步验证、番茄账号绑定方式
	settings := sitesettings.New(*settingsFile)
	if err := settings.Load(); err != nil {
		logger.Fatalf("站点设置加载失败: %v", err)
	}
	srv.settings = settings
	view := settings.View()
	logger.Printf("站点设置: 访问密码 %s，两步验证 %s，番茄账号绑定 %s",
		enabledText(view.Access.Enabled), enabledText(view.TwoFA.Enabled), view.Fanqie.Mode)

	srv.fanqie = newFanqieAccounts(fqapi.NewAccount(*accountFile), settings, logger)

	// 恢复上次登录的番茄账号（Cookie 失效时会自动忽略）；仅服务端保存模式需要
	if srv.fanqie.Server() != nil {
		loadCtx, loadCancel := context.WithTimeout(context.Background(), 15*time.Second)
		if u := srv.fanqie.Server().Load(loadCtx); u != nil {
			logger.Printf("已恢复番茄账号: %s", u.Name)
		}
		loadCancel()
	}

	if err := srv.web.Warmup(context.Background()); err != nil {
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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

func (s *server) routes(mux *http.ServeMux) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		log.Fatalf("静态资源挂载失败: %v", err)
	}
	// 首页
	mux.HandleFunc("/home", s.handleHomePage)
	mux.HandleFunc("/reader", s.handleReaderPage)
	mux.HandleFunc("/login", s.handleLoginPage)
	mux.HandleFunc("/usage", s.handleUsagePage)

	// 站点访问密码 / 两步验证 / 站点设置
	mux.HandleFunc("/api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("/api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/settings/access", s.handleSettingsAccess)
	mux.HandleFunc("/api/settings/2fa/start", s.handleSettings2FAStart)
	mux.HandleFunc("/api/settings/2fa/enable", s.handleSettings2FAEnable)
	mux.HandleFunc("/api/settings/2fa/disable", s.handleSettings2FADisable)
	mux.HandleFunc("/api/settings/fanqie", s.handleSettingsFanqie)

	// 静态资源（阅读器页面等）
	fileServer := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 根路径直接展示首页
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

	// 番茄账号：扫码登录、书架同步、阅读进度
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
	mux.HandleFunc("/api/device/pool/rotate", s.handleDevicePoolRotate)
	mux.HandleFunc("/api/device/pool/refill", s.handleDevicePoolRefill)
	mux.HandleFunc("/api/device/pool/reset", s.handleDevicePoolReset)
	mux.HandleFunc("/api/sign/status", s.handleSignStatus)
	mux.HandleFunc("/api/font/reload", s.handleFontReload)
	mux.HandleFunc("/api/prefetch", s.handlePrefetch)
	mux.HandleFunc("/api/prefetch/status", s.handlePrefetchStatus)
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dev := s.api.Device()
	resp := map[string]any{
		"ok":         true,
		"fontMap":    s.dec.Size(),
		"bookId":     s.bookID,
		"deviceId":   "",
		"installId":  "",
		"pool":       nil,
		"serverTime": time.Now().Format(time.RFC3339),
	}
	if s.pool != nil {
		resp["pool"] = s.pool.Status()
	}
	if dev != nil {
		resp["deviceId"] = dev.DeviceID
		resp["installId"] = dev.InstallID
	}
	resp["signer"] = map[string]any{
		"pure":       true,
		"unidbg":     s.signConnected,
		"serviceURL": s.signURL,
		"novel":      s.novel != nil,
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleDevice 触发设备注册 + 内容密钥申请。
func (s *server) handleDevice(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	if s.pool != nil {
		if err := s.pool.Ensure(ctx); err != nil {
			writeErr(w, http.StatusBadGateway, "设备池初始化失败", err)
			return
		}
	} else if err := s.api.EnsureKey(ctx); err != nil {
		writeErr(w, http.StatusBadGateway, "设备初始化失败", err)
		return
	}
	s.saveDevice()
	dev := s.api.Device()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"deviceId":  dev.DeviceID,
		"installId": dev.InstallID,
		"model":     dev.Model,
		"brand":     dev.Brand,
	})
}

// handleBook 返回书籍信息与目录。
// GET /api/book/{bookId}
func (s *server) handleBook(w http.ResponseWriter, r *http.Request) {
	bookID := strings.TrimPrefix(r.URL.Path, "/api/book/")
	bookID = strings.Trim(bookID, "/")
	if bookID == "" {
		bookID = s.bookID
	}
	if bookID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 bookId"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	book, err := s.api.WebBookInfo(ctx, bookID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "目录获取失败", err)
		return
	}
	chapters := book.Chapters

	// 目录接口不含书名，从详情页补齐（失败不影响目录返回）
	title, author := book.Title, book.Author
	if title == "" {
		if t, a, e := s.api.FetchBookMeta(ctx, bookID); e == nil {
			title, author = t, a
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"bookId":   bookID,
		"title":    s.decode(title),
		"author":   s.decode(author),
		"chapters": chapters,
		"count":    len(chapters),
	})
}

// handleChapter 返回解密后的章节正文。
// GET /api/chapter/{itemId}?bookId=xxx
func (s *server) handleChapter(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimPrefix(r.URL.Path, "/api/chapter/")
	itemID = strings.Trim(itemID, "/")
	if itemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 itemId"})
		return
	}
	bookID := r.URL.Query().Get("bookId")
	if bookID == "" {
		bookID = s.bookID
	}

	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()

	entry, cached := s.prefetch.Request(bookID, fqapi.ChapterMeta{ItemID: itemID})
	if !cached && s.prefetch.Paused() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":       "章节加载失败",
			"detail":      "连续取章触发了番茄风控，已暂停取章，请稍后再试",
			"rateLimited": "1",
			"status":      s.prefetch.Status(),
		})
		return
	}
	var err error
	if !cached {
		entry, err = s.prefetch.WaitFor(ctx, itemID, 120*time.Second)
	}
	if err != nil {
		s.logger.Printf("取章失败 %s: %v", itemID, err)
		if fqapi.IsRateLimited(err) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error":       "章节加载失败",
				"detail":      "番茄签名服务被限流，请稍后重试（连续翻页或批量抓取会触发限制）",
				"rateLimited": "1",
				"status":      s.prefetch.Status(),
			})
			return
		}
		writeErr(w, http.StatusBadGateway, "章节拉取失败", err)
		return
	}

	s.saveDevice()

	source := entry.Source
	if cached {
		source += "+cache"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"itemId":  itemID,
		"title":   entry.Title,
		"content": entry.Content,
		"length":  entry.WordCount,
		"hasPUA":  font.HasPUA(entry.Content),
		"cached":  cached,
		"source":  source,
		"status":  s.prefetch.Status(),
	})
}

// saveDevice 把设备状态写盘，下次启动直接复用。
//
// 启用设备池时由池子自己持久化（含各槽健康状态）；否则退回旧版单设备文件。
func (s *server) saveDevice() {
	if s.pool != nil {
		if err := s.pool.Save(); err != nil {
			s.logger.Printf("设备池保存失败: %v", err)
		}
		return
	}
	if s.deviceFile == "" {
		return
	}
	st := s.api.ExportDevice()
	if st == nil {
		return
	}
	if err := fqapi.SaveDeviceFile(s.deviceFile, st); err != nil {
		s.logger.Printf("设备身份保存失败: %v", err)
	}
}

func loadFontMap(dec *font.Decoder, preferred string) (string, error) {
	return dec.AutoLoad(preferred, "data/font_map.json", "/app/data/font_map.json", "/app/defaults/font_map.json")
}

// handleFontReload 热加载字体映射表。
// POST /api/font/reload  body: {"path": "/app/data/font_map.json"}
func (s *server) handleFontReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var err error
	if req.Path == "" {
		_, err = loadFontMap(s.dec, "")
	} else {
		err = s.dec.Load(req.Path)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "映射表加载失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entries": s.dec.Size()})
}

// handleSearch 优先查询番茄全站，失败时搜索首页书目。
// GET /api/search?q=关键词
func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 q 参数"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	// 优先走带签名的网页会话；失败时回退到匿名请求
	results, err := s.searchWithSession(ctx, q)
	if err != nil {
		if fbRes, fbErr := s.api.WebSearch(ctx, q); fbErr == nil {
			results, err = fbRes, nil
		}
	}
	if err != nil {
		homeCtx, homeCancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer homeCancel()
		results, err = s.searchHome(homeCtx, q)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "站内搜索暂时不可用"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"q": q, "results": results, "count": len(results), "scope": "home"})
		return
	}
	for i := range results {
		results[i].Title = s.decode(results[i].Title)
		results[i].Author = s.decode(results[i].Author)
		results[i].Abstract = s.decode(results[i].Abstract)
	}
	writeJSON(w, http.StatusOK, map[string]any{"q": q, "results": results, "count": len(results)})
}

// ---- 工具 ----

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

// envOrInt 返回整数环境变量值。
func envOrInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// envOr 返回环境变量值，为空时用默认值。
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

// enabledText 把开关转成日志里的中文。
func enabledText(v bool) string {
	if v {
		return "已开启"
	}
	return "未开启"
}

// withCORS 处理跨域预检。
//
// 不设置 Access-Control-Allow-Origin：服务端持有登录会话，
// 若放开任意来源，任何网页都能借用户浏览器读取书架、改写阅读进度。
// 页面与接口同源加载，不需要跨域。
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
