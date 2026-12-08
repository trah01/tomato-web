package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/fanqieweb/internal/appupdate"
	"github.com/local/fanqieweb/internal/font"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/sitesettings"
)

func TestSearchAndHomePageRoutes(t *testing.T) {
	srv := &App{}
	mux := http.NewServeMux()
	srv.routes(mux)

	t.Run("search page serves html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/search?q=%E9%87%8D%E5%B7%A5", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /search status=%d, want 200", rec.Code)
		}
		ct := rec.Header().Get("Content-Type")
		if !strings.Contains(ct, "text/html") {
			t.Fatalf("GET /search content-type=%q, want text/html", ct)
		}
		body := rec.Body.String()
		for _, want := range []string{`id="search-form"`, `id="result-list"`, `/api/search?q=`} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET /search body missing %q", want)
			}
		}
	})

	t.Run("home search form navigates to search page", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status=%d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `action="/search"`) {
			t.Fatalf("home page missing action=\"/search\"")
		}
		if strings.Contains(body, `id="search-panel"`) {
			t.Fatalf("home page should no longer contain inline search-panel dropdown")
		}
	})

	t.Run("all main pages pin site settings, shared client helpers and about script in topbar", func(t *testing.T) {
		for _, path := range []string{"/", "/search", "/reader"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status=%d, want 200", path, rec.Code)
			}
			body := rec.Body.String()
			for _, want := range []string{`id="btn-settings"`, `/site-settings.css`, `/client.js`, `/settings-about.js`, `/home-settings.js`} {
				if !strings.Contains(body, want) {
					t.Fatalf("GET %s missing %q", path, want)
				}
			}
			if strings.Contains(body, "async function api(") {
				t.Fatalf("GET %s should reuse /client.js instead of duplicating inline api()", path)
			}
		}
	})

	t.Run("static assets remain reachable at root path", func(t *testing.T) {
		for _, asset := range []string{
			"/site-settings.css", "/reader-base.css", "/reader-panels.css",
			"/client.js", "/account-core.js", "/reader-state.js", "/reader-chapters.js", "/reader-account.js",
			"/settings-about.js", "/home-settings.js", "/history-sync.js", "/reader-editor-header.png",
		} {
			req := httptest.NewRequest(http.MethodGet, asset, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
				t.Fatalf("GET %s status=%d len=%d", asset, rec.Code, rec.Body.Len())
			}
		}
	})

	t.Run("home and reader pages load history-sync module for cross-device diff", func(t *testing.T) {
		for _, path := range []string{"/", "/reader"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status=%d, want 200", path, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), `/history-sync.js`) {
				t.Fatalf("GET %s missing /history-sync.js", path)
			}
		}
	})

	t.Run("reader topbar supports drawer auto-hide on scroll", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/reader-state.js", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /reader-state.js status=%d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`if (usesWindowTheme()) hidden = false;`,
			`bar.classList.toggle("hide", hidden);`,
			`bar.inert = hidden;`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("/reader-state.js missing drawer toggle %q", want)
			}
		}
	})

	t.Run("desktop mode injects macOS full-size titlebar attribute on html", func(t *testing.T) {
		got := injectDesktopMacAttr([]byte("<!doctype html>\n<html lang=\"zh-CN\">\n<head></head></html>"))
		if !strings.Contains(string(got), `<html data-desktop-mac="1" lang="zh-CN">`) {
			t.Fatalf("injectDesktopMacAttr got %q", string(got))
		}
	})

	t.Run("reader window themes serve responsive css and interactive scripts without screenshot backgrounds", func(t *testing.T) {
		for _, asset := range []string{
			"/reader-window-data.js",
			"/reader-document.js",
			"/reader-editor.js",
			"/reader-document.css",
			"/reader-editor.css",
		} {
			req := httptest.NewRequest(http.MethodGet, asset, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
				t.Fatalf("GET %s status=%d len=%d", asset, rec.Code, rec.Body.Len())
			}
			body := rec.Body.String()
			if strings.HasSuffix(asset, ".css") {
				if !strings.Contains(body, "var(--win-scale") {
					t.Fatalf("%s missing responsive --win-scale variable", asset)
				}
				for _, legacyPNG := range []string{"reader-wps-header.png", "reader-editor-header.png", "reader-wps-footer.png", "reader-editor-footer.png"} {
					if strings.Contains(body, legacyPNG) {
						t.Fatalf("%s still references static screenshot %q", asset, legacyPNG)
					}
				}
			}
		}

		req := httptest.NewRequest(http.MethodGet, "/reader", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		readerHTML := rec.Body.String()
		for _, want := range []string{
			`/reader-window-data.js`,
			`/reader-document.js`,
			`/reader-editor.js`,
			`/reader-chapters.js`,
		} {
			if !strings.Contains(readerHTML, want) {
				t.Fatalf("/reader missing %q", want)
			}
		}
		chReq := httptest.NewRequest(http.MethodGet, "/reader-chapters.js", nil)
		chRec := httptest.NewRecorder()
		mux.ServeHTTP(chRec, chReq)
		if !strings.Contains(chRec.Body.String(), `notifyWindowThemeChapterChange()`) {
			t.Fatal("/reader-chapters.js missing notifyWindowThemeChapterChange()")
		}
	})
}

func TestDevicePoolSizeEndpoint(t *testing.T) {
	dir := t.TempDir()
	st := sitesettings.New(filepath.Join(dir, "settings.json"))
	if err := st.Load(); err != nil {
		t.Fatalf("Load settings: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := pool.New(pool.Options{
		Path: filepath.Join(dir, "pool.json"),
		Size: 3,
	})
	defer p.Close()

	srv := &App{rootCtx: ctx, pool: p, settings: st}
	mux := http.NewServeMux()
	srv.routes(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/device/pool/size", strings.NewReader(`{"size":8}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/device/pool/size status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK       bool `json:"ok"`
		Expanded bool `json:"expanded"`
		Pool     struct {
			Size    int `json:"size"`
			MaxSize int `json:"maxSize"`
		} `json:"pool"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.OK || !resp.Expanded || resp.Pool.Size != 8 || resp.Pool.MaxSize != pool.MaxSize {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if st.PoolSize() != 8 {
		t.Fatalf("settings PoolSize=%d, want 8", st.PoolSize())
	}

	badReq := httptest.NewRequest(http.MethodPost, "/api/device/pool/size", strings.NewReader(`{"size":99}`))
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range size status=%d, want 400", badRec.Code)
	}
}

func TestAppMetaAndOpenURLEndpoints(t *testing.T) {
	var opened string
	srv := &App{
		desktop: true,
		updater: appupdate.NewManager(appupdate.ManagerOptions{
			Version: "v1.2.3",
			Desktop: true,
		}),
		openURL: func(u string) error {
			opened = u
			return nil
		},
	}
	mux := http.NewServeMux()
	srv.routes(mux)

	// GET /api/app/info
	req := httptest.NewRequest(http.MethodGet, "/api/app/info", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/app/info status=%d", rec.Code)
	}
	var info appupdate.AppInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("decode info: %v", err)
	}
	if info.Version != "v1.2.3" || !info.Desktop || info.RepoURL != appupdate.RepoURL {
		t.Fatalf("unexpected info: %+v", info)
	}

	// POST /api/app/open-url (valid https)
	openReq := httptest.NewRequest(http.MethodPost, "/api/app/open-url", strings.NewReader(`{"url":"https://github.com/trah01/tomato-web"}`))
	openRec := httptest.NewRecorder()
	mux.ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusOK || opened != "https://github.com/trah01/tomato-web" {
		t.Fatalf("open-url status=%d opened=%q", openRec.Code, opened)
	}

	// POST /api/app/open-url (reject file://)
	badReq := httptest.NewRequest(http.MethodPost, "/api/app/open-url", strings.NewReader(`{"url":"file:///etc/passwd"}`))
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("file:// open-url status=%d, want 400", badRec.Code)
	}
}

func TestEmbeddedFontMapFallback(t *testing.T) {
	dec := font.New()
	loaded, err := loadFontMap(dec, "", t.TempDir())
	if err != nil {
		t.Fatalf("loadFontMap failed: %v", err)
	}
	if dec.Size() == 0 {
		t.Fatalf("expected non-empty font map, loaded=%q", loaded)
	}
}

func TestRateLimitDetailReflectsActiveSignMode(t *testing.T) {
	srv := &App{signMode: "pure"}
	if strings.Contains(srv.rateLimitDetail(), "签名服务") {
		t.Fatalf("pure 模式不应误导为外部签名服务限流: %s", srv.rateLimitDetail())
	}
	srv.signMode = "auto"
	if !strings.Contains(srv.rateLimitDetail(), "unidbg") || !strings.Contains(srv.rateLimitDetail(), "纯算") {
		t.Fatalf("auto 模式应说明双通道限流状态: %s", srv.rateLimitDetail())
	}
	srv.signMode = "unidbg"
	if !strings.Contains(srv.rateLimitDetail(), "unidbg") {
		t.Fatalf("unidbg 模式应指明签名服务限流: %s", srv.rateLimitDetail())
	}
}

type fakeWindow struct {
	frameless  bool
	fullscreen bool
	maximised  bool
	minimised  int
	closed     int
	darkTheme  bool
	bg         [3]uint8
}

func (f *fakeWindow) Frameless() bool               { return f.frameless }
func (f *fakeWindow) IsFullscreen() bool            { return f.fullscreen }
func (f *fakeWindow) SetFullscreen(on bool) bool    { f.fullscreen = on; return f.fullscreen }
func (f *fakeWindow) ToggleFullscreen() bool        { f.fullscreen = !f.fullscreen; return f.fullscreen }
func (f *fakeWindow) IsMaximised() bool             { return f.maximised }
func (f *fakeWindow) ToggleMaximise() bool          { f.maximised = !f.maximised; return f.maximised }
func (f *fakeWindow) Minimise()                     { f.minimised++ }
func (f *fakeWindow) CloseWindow()                  { f.closed++ }
func (f *fakeWindow) SetDarkTheme(dark bool)        { f.darkTheme = dark }
func (f *fakeWindow) SetBackground(r, g, b uint8)   { f.bg = [3]uint8{r, g, b} }

func TestDesktopStartupRestoresAccountBeforeAsyncWarmup(t *testing.T) {
	dir := t.TempDir()
	// 复现旧配置中 fanqie.mode 仍为 browser、且窗口首帧先于异步 warmup 请求 /api/account 的场景
	st := sitesettings.New(filepath.Join(dir, "settings.json"))
	if err := st.Load(); err != nil {
		t.Fatalf("Load settings: %v", err)
	}
	if err := st.SetFanqieMode(sitesettings.ModeBrowser); err != nil {
		t.Fatalf("SetFanqieMode: %v", err)
	}
	acctRaw := `{"user":{"id":"9527","name":"桌面读者","isVip":true},"domain":"fanqienovel.com","cookie":"sessionid=desk9527"}`
	if err := os.WriteFile(filepath.Join(dir, "account.json"), []byte(acctRaw), 0o600); err != nil {
		t.Fatalf("write account.json: %v", err)
	}

	app, err := New(context.Background(), Config{
		DataDir: dir,
		Desktop: true,
	})
	if err != nil {
		t.Fatalf("New desktop app: %v", err)
	}
	defer app.Close()

	// 不调用 StartBackground，直接模拟窗口首帧请求 GET /api/account
	req := httptest.NewRequest(http.MethodGet, "/api/account", nil)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/account status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Mode     string `json:"mode"`
		LoggedIn bool   `json:"loggedIn"`
		User     struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal /api/account: %v", err)
	}
	if !got.LoggedIn || got.Mode != sitesettings.ModeServer || got.User.Name != "桌面读者" {
		t.Fatalf("GET /api/account on startup = %+v, want loggedIn=true mode=server user=桌面读者", got)
	}
}

func TestDesktopHTMLInjectionAndWindowEndpoint(t *testing.T) {
	fw := &fakeWindow{frameless: true}
	srv := &App{desktop: true, window: fw}
	mux := http.NewServeMux()
	srv.routes(mux)

	// 根路径 `/` 由 Wails 自动注入 runtime.js，不应重复注入，但应注入桌面属性与 /desktop-window.js
	rootReq := httptest.NewRequest(http.MethodGet, "/", nil)
	rootRec := httptest.NewRecorder()
	mux.ServeHTTP(rootRec, rootReq)
	rootBody := rootRec.Body.String()
	for _, want := range []string{`data-desktop="1"`, `data-desktop-frameless="1"`, `/desktop-window.js`} {
		if !strings.Contains(rootBody, want) {
			t.Fatalf("GET / missing %q", want)
		}
	}
	if strings.Contains(rootBody, `/wails/runtime.js`) {
		t.Fatal("GET / should not duplicate /wails/runtime.js")
	}

	// 子页面 `/reader`、`/search`、`/usage` 需补齐 /wails/ipc.js 与 /wails/runtime.js 以支持无框拖拽、缩放及窗口控制
	for _, p := range []string{"/reader", "/search", "/usage"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		body := rec.Body.String()
		ipcIdx := strings.Index(body, `/wails/ipc.js`)
		rtIdx := strings.Index(body, `/wails/runtime.js`)
		if ipcIdx < 0 || rtIdx < 0 || ipcIdx > rtIdx {
			t.Fatalf("GET %s expected /wails/ipc.js before /wails/runtime.js (ipc=%d rt=%d)", p, ipcIdx, rtIdx)
		}
		if !strings.Contains(body, `/desktop-window.js`) {
			t.Fatalf("GET %s missing /desktop-window.js", p)
		}
	}

	// /desktop-window.js 静态资源可访问
	jsReq := httptest.NewRequest(http.MethodGet, "/desktop-window.js", nil)
	jsRec := httptest.NewRecorder()
	mux.ServeHTTP(jsRec, jsReq)
	if jsRec.Code != http.StatusOK || jsRec.Body.Len() == 0 {
		t.Fatalf("GET /desktop-window.js status=%d len=%d", jsRec.Code, jsRec.Body.Len())
	}

	// POST /api/app/window 切换全屏、最大化、主题色与关闭
	for _, tc := range []struct {
		body  string
		check func() bool
		desc  string
	}{
		{`{"action":"toggle-fullscreen"}`, func() bool { return fw.fullscreen }, "toggle-fullscreen on"},
		{`{"action":"toggle-maximize"}`, func() bool { return fw.maximised }, "toggle-maximize on"},
		{`{"action":"minimize"}`, func() bool { return fw.minimised == 1 }, "minimize"},
		{`{"action":"sync-theme","dark":true,"bg":"#16181c"}`, func() bool { return fw.darkTheme && fw.bg == [3]uint8{0x16, 0x18, 0x1c} }, "sync-theme"},
		{`{"action":"close"}`, func() bool { return fw.closed == 1 }, "close"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/app/window", strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !tc.check() {
			t.Fatalf("POST /api/app/window (%s) status=%d body=%s", tc.desc, rec.Code, rec.Body.String())
		}
	}
}

