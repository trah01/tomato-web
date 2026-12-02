package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/sitesettings"
)

func TestSearchAndHomePageRoutes(t *testing.T) {
	srv := &server{}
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

	t.Run("all main pages pin site settings button in topbar", func(t *testing.T) {
		for _, path := range []string{"/", "/search", "/reader"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status=%d, want 200", path, rec.Code)
			}
			body := rec.Body.String()
			for _, want := range []string{`id="btn-settings"`, `/site-settings.css`, `/home-settings.js`} {
				if !strings.Contains(body, want) {
					t.Fatalf("GET %s missing %q", path, want)
				}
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

	srv := &server{rootCtx: ctx, pool: p, settings: st}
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
