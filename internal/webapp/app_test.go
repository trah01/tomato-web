package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

	t.Run("all main pages pin site settings and about script in topbar", func(t *testing.T) {
		for _, path := range []string{"/", "/search", "/reader"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status=%d, want 200", path, rec.Code)
			}
			body := rec.Body.String()
			for _, want := range []string{`id="btn-settings"`, `/site-settings.css`, `/settings-about.js`, `/home-settings.js`} {
				if !strings.Contains(body, want) {
					t.Fatalf("GET %s missing %q", path, want)
				}
			}
		}
	})

	t.Run("static assets remain reachable at root path", func(t *testing.T) {
		for _, asset := range []string{"/site-settings.css", "/settings-about.js", "/home-settings.js", "/reader-editor-header.png"} {
			req := httptest.NewRequest(http.MethodGet, asset, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
				t.Fatalf("GET %s status=%d len=%d", asset, rec.Code, rec.Body.Len())
			}
		}
	})

	t.Run("reader topbar supports drawer auto-hide on scroll", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/reader", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /reader status=%d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`if (usesWindowTheme()) hidden = false;`,
			`bar.classList.toggle("hide", hidden);`,
			`bar.inert = hidden;`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET /reader missing drawer toggle %q", want)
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
			`notifyWindowThemeChapterChange()`,
		} {
			if !strings.Contains(readerHTML, want) {
				t.Fatalf("/reader missing %q", want)
			}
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

