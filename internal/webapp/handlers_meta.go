package webapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/local/fanqieweb/data"
	"github.com/local/fanqieweb/internal/appupdate"
	"github.com/local/fanqieweb/internal/font"
	"github.com/local/fanqieweb/internal/webassets"
)

func (s *App) handleHomePage(w http.ResponseWriter, _ *http.Request) {
	s.serveHTMLPage(w, "home.html", "首页未构建", "no-cache")
}

func (s *App) handleSearchPage(w http.ResponseWriter, _ *http.Request) {
	s.serveHTMLPage(w, "search.html", "搜索页面缺失", "no-cache")
}

func (s *App) handleReaderPage(w http.ResponseWriter, _ *http.Request) {
	s.serveHTMLPage(w, "index.html", "阅读器页面缺失", "no-cache")
}

func (s *App) handleUsagePage(w http.ResponseWriter, _ *http.Request) {
	s.serveHTMLPage(w, "usage.html", "使用说明页面缺失", "no-cache")
}

func (s *App) handleLoginPage(w http.ResponseWriter, _ *http.Request) {
	s.writeLoginPage(w)
}

func (s *App) writeLoginPage(w http.ResponseWriter) {
	s.serveHTMLPage(w, "login.html", "登录页面缺失", "no-store")
}

func (s *App) serveHTMLPage(w http.ResponseWriter, name, errMsg, cacheControl string) {
	raw, err := webassets.ReadPage(name)
	if err != nil {
		http.Error(w, errMsg, http.StatusInternalServerError)
		return
	}
	if s.desktop && runtime.GOOS == "darwin" {
		raw = injectDesktopMacAttr(raw)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", cacheControl)
	_, _ = w.Write(raw)
}

func injectDesktopMacAttr(raw []byte) []byte {
	return bytes.Replace(raw, []byte("<html "), []byte(`<html data-desktop-mac="1" `), 1)
}

func loadFontMap(dec *font.Decoder, preferred, dataDir string) (string, error) {
	candidates := []string{preferred}
	if dataDir != "" {
		candidates = append(candidates, filepath.Join(dataDir, "font_map.json"))
	}
	candidates = append(candidates, "data/font_map.json", "/app/data/font_map.json", "/app/defaults/font_map.json")
	if loaded, err := dec.AutoLoad(candidates...); err == nil {
		return loaded, nil
	} else if preferred != "" {
		return "", err
	}
	if len(data.DefaultFontMap) > 0 {
		if err := dec.LoadBytes(data.DefaultFontMap); err != nil {
			return "", fmt.Errorf("内置字体映射表解析失败: %w", err)
		}
		return "embedded:font_map.json", nil
	}
	return "", errors.New("未找到字体映射表")
}

func (s *App) ensureUpdater() *appupdate.Manager {
	if s.updater == nil {
		s.updater = appupdate.NewManager(appupdate.ManagerOptions{
			Version: appupdate.Version,
			Desktop: s.desktop,
		})
	}
	return s.updater
}

// handleAppInfo 返回当前版本、项目仓库、运行模式以及是否支持应用内更新。
// GET /api/app/info
func (s *App) handleAppInfo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.ensureUpdater().Info())
}

// handleUpdateCheck 从 GitHub Releases 检查最新版本。
// GET /api/app/update/check
func (s *App) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	mgr := s.ensureUpdater()
	res, err := mgr.Check(ctx)
	if err != nil {
		if errors.Is(err, appupdate.ErrNoRelease) {
			info := mgr.Info()
			writeJSON(w, http.StatusOK, map[string]any{
				"currentVersion": info.Version,
				"latestVersion":  "",
				"releaseUrl":     info.ReleasesURL,
				"hasUpdate":      false,
				"noRelease":      true,
				"message":        err.Error(),
				"canInAppUpdate": false,
			})
			return
		}
		writeErr(w, http.StatusBadGateway, "检查更新失败", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleUpdateInstall 启动 macOS 应用内下载安装并重启流程。
// POST /api/app/update/install
func (s *App) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	mgr := s.ensureUpdater()
	parent := s.rootCtx
	if parent == nil {
		parent = context.Background()
	}
	if err := mgr.StartInstall(parent); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":     true,
		"status": mgr.Status(),
	})
}

// handleUpdateStatus 查询应用内更新下载/安装进度。
// GET /api/app/update/status
func (s *App) handleUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.ensureUpdater().Status())
}

// handleOpenURL 在桌面模式下调用系统默认浏览器打开外部 http/https 链接。
// POST /api/app/open-url {"url":"https://..."}
func (s *App) handleOpenURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求内容不完整"})
		return
	}
	raw := strings.TrimSpace(req.URL)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仅允许打开合法的 http/https 链接"})
		return
	}
	if s.openURL == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "当前模式无需通过后端打开外部链接"})
		return
	}
	if err := s.openURL(u.String()); err != nil {
		writeErr(w, http.StatusInternalServerError, "打开链接失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
