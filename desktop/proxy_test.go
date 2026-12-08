package main

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestResolveDataDir(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "custom-data")
	t.Setenv("FQ_DATA_DIR", custom)
	got, err := resolveDataDir()
	if err != nil || got != custom {
		t.Fatalf("resolveDataDir(env) = (%q, %v), want %q", got, err, custom)
	}

	t.Setenv("FQ_DATA_DIR", "")
	def, err := resolveDataDir()
	if err != nil {
		t.Fatalf("resolveDataDir(default) err: %v", err)
	}
	if filepath.Base(def) != desktopDirName {
		t.Fatalf("resolveDataDir(default) = %q, want suffix %q", def, desktopDirName)
	}
}

func TestReverseProxyPreservesMethodQueryHeadersAndBody(t *testing.T) {
	target, _ := url.Parse("http://127.0.0.1:18080")

	var (
		gotHost   string
		gotPath   string
		gotQuery  string
		gotCookie string
		gotEnc    string
		gotBody   string
	)
	transport := rtFunc(func(r *http.Request) (*http.Response, error) {
		gotHost = r.Host
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotCookie = r.Header.Get("X-FQ-Cookie")
		gotEnc = r.Header.Get("Accept-Encoding")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)

		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Type", "application/json")
		rec.WriteHeader(http.StatusOK)
		_, _ = rec.Write([]byte(`{"ok":true}`))
		return rec.Result(), nil
	})

	proxy := newReverseProxy(target, transport, log.New(io.Discard, "", 0))

	req := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/search?q=test", strings.NewReader(`{"bookId":"123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FQ-Cookie", "sessionid=abc")
	req.Header.Set("Accept-Encoding", "gzip, br")

	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	if gotHost != "127.0.0.1:18080" {
		t.Fatalf("upstream Host=%q, want 127.0.0.1:18080", gotHost)
	}
	if gotPath != "/api/search" || gotQuery != "q=test" {
		t.Fatalf("upstream path/query = %q?%q", gotPath, gotQuery)
	}
	if gotCookie != "sessionid=abc" {
		t.Fatalf("X-FQ-Cookie=%q, want sessionid=abc", gotCookie)
	}
	if gotEnc != "" {
		t.Fatalf("Accept-Encoding=%q, want empty", gotEnc)
	}
	if gotBody != `{"bookId":"123"}` {
		t.Fatalf("body=%q", gotBody)
	}
	if strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("response=%q", rec.Body.String())
	}
}

func TestMacTitleBarHidden(t *testing.T) {
	tb := macTitleBar()
	if tb == nil {
		t.Fatal("macTitleBar() returned nil")
	}
	if !tb.TitlebarAppearsTransparent || !tb.HideTitle || !tb.FullSizeContent || tb.HideTitleBar {
		t.Fatalf("unexpected macTitleBar() = %+v, want transparent hidden-title full-size content", tb)
	}
}

func TestUseFramelessWindowByOS(t *testing.T) {
	if !useFramelessWindow("windows") {
		t.Fatal("expected windows to use frameless window for custom titlebar")
	}
	if !useFramelessWindow("linux") {
		t.Fatal("expected linux to use frameless window for custom titlebar")
	}
	if useFramelessWindow("darwin") {
		t.Fatal("expected darwin to keep native hidden-titlebar inset traffic lights")
	}
}
