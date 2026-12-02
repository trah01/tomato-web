package main

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
)

//go:embed all:static
var staticFS embed.FS

//go:embed static/login.html
var loginHTML []byte

//go:embed static/home.html
var homeHTML []byte

func homePage() []byte {
	if len(homeHTML) == 0 {
		return []byte(fmt.Sprintf("<html><body>%s</body></html>", "首页未构建"))
	}
	return homeHTML
}

func (s *server) handleHomePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(homePage())
}

func (s *server) handleSearchPage(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(staticFS, "static/search.html")
	if err != nil {
		http.Error(w, "搜索页面缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *server) handleReaderPage(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(staticFS, "static/index.html")
	if err != nil {
		http.Error(w, "阅读器页面缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *server) handleUsagePage(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(staticFS, "static/usage.html")
	if err != nil {
		http.Error(w, "使用说明页面缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	s.writeLoginPage(w)
}

func (s *server) writeLoginPage(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(loginHTML)
}
