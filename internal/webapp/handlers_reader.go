package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/local/fanqieweb/internal/font"
	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/web"
)

func (s *App) handleHealth(w http.ResponseWriter, r *http.Request) {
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
	resp["signer"] = s.signStatusSnapshot()
	writeJSON(w, http.StatusOK, resp)
}

func (s *App) handleDevice(w http.ResponseWriter, r *http.Request) {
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
	if dev == nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "设备尚未就绪"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"deviceId":  dev.DeviceID,
		"installId": dev.InstallID,
		"model":     dev.Model,
		"brand":     dev.Brand,
	})
}

func (s *App) handleBook(w http.ResponseWriter, r *http.Request) {
	bookID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/book/"), "/")
	if bookID == "" {
		bookID = s.bookID
	}
	if bookID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 bookId"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	book, err := s.api.BookInfo(ctx, bookID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "目录获取失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bookId":   bookID,
		"title":    s.decode(book.Title),
		"author":   s.decode(book.Author),
		"chapters": book.Chapters,
		"count":    len(book.Chapters),
	})
}

func (s *App) rateLimitDetail() string {
	s.signMu.RLock()
	mode := s.signMode
	s.signMu.RUnlock()
	switch mode {
	case "unidbg":
		return "番茄 unidbg 签名服务触发风控限流，冷却结束后将自动重试"
	case "auto":
		return "取章触发番茄风控限流（unidbg 与本地纯算保底均受限，可能为当前出口 IP 频控），冷却结束后将自动重试"
	default:
		return "取章触发番茄风控限流，已自动轮换设备并进入短暂冷却，到时将自动重试"
	}
}

func (s *App) upcomingChapters(bookID, itemID string) (web.ChapterMeta, []web.ChapterMeta) {
	cur := web.ChapterMeta{ItemID: itemID}
	if s.api == nil || bookID == "" {
		return cur, nil
	}
	chs := s.api.CachedChapters(bookID)
	for i := range chs {
		if chs[i].ItemID == itemID {
			limit := s.prefetch.Batch()
			end := min(len(chs), i+limit)
			return chs[i], chs[i+1 : end]
		}
	}
	return cur, nil
}

func (s *App) handleChapter(w http.ResponseWriter, r *http.Request) {
	itemID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/chapter/"), "/")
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

	targetMeta, upcoming := s.upcomingChapters(bookID, itemID)
	entry, cached := s.prefetch.RequestWithNeighbors(bookID, targetMeta, upcoming)
	if !cached && s.prefetch.Paused() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":       "章节加载失败",
			"detail":      s.rateLimitDetail(),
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
				"detail":      s.rateLimitDetail(),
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

func (s *App) saveDevice() {
	if s.pool != nil {
		if err := s.pool.Save(); err != nil {
			s.logger.Printf("设备池保存失败: %v", err)
		}
		return
	}
	if s.deviceFile == "" {
		return
	}
	if st := s.api.ExportDevice(); st != nil {
		if err := pool.SaveDeviceFile(s.deviceFile, st); err != nil {
			s.logger.Printf("设备身份保存失败: %v", err)
		}
	}
}

func (s *App) handleFontReload(w http.ResponseWriter, r *http.Request) {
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
		_, err = loadFontMap(s.dec, "", s.dataDir)
	} else {
		err = s.dec.Load(req.Path)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "映射表加载失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entries": s.dec.Size()})
}

func (s *App) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 q 参数"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	// 五级保底：番茄主站 SDK 搜索(aid=1967，不消耗设备池) → App 书城搜索 → 网页会话搜索 → 网页匿名搜索 → 首页缓存书目检索
	var (
		results []web.SearchResult
		err     error
		source  string
	)
	if res, e := s.api.FanqieSDKSearch(ctx, q); e == nil && len(res) > 0 {
		results, source = res, "sdk"
	} else {
		err = e
	}
	if len(results) == 0 {
		if res, e := s.api.AppSearch(ctx, q); e == nil && len(res) > 0 {
			results, err, source = res, nil, "app"
		}
	}
	if len(results) == 0 {
		if res, e := s.searchWithSession(ctx, q); e == nil && len(res) > 0 {
			results, err, source = res, nil, "web-session"
		}
	}
	if len(results) == 0 {
		if res, e := s.api.Web().Search(ctx, q); e == nil && len(res) > 0 {
			results, err, source = res, nil, "web"
		}
	}
	if len(results) == 0 {
		homeCtx, homeCancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer homeCancel()
		homeRes, homeErr := s.searchHome(homeCtx, q)
		if homeErr != nil && err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "站内搜索暂时不可用"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"q": q, "results": homeRes, "count": len(homeRes), "scope": "home"})
		return
	}
	for i := range results {
		results[i].Title = s.decode(results[i].Title)
		results[i].Author = s.decode(results[i].Author)
		results[i].Abstract = s.decode(results[i].Abstract)
	}
	writeJSON(w, http.StatusOK, map[string]any{"q": q, "results": results, "count": len(results), "source": source})
}

func (s *App) searchWithSession(ctx context.Context, keyword string) ([]web.SearchResult, error) {
	vals := url.Values{
		"filter":     {"127,127,127,127"},
		"page_count": {"10"},
		"page_index": {"0"},
		"query_type": {"0"},
		"query_word": {keyword},
	}
	raw, err := s.web.Get(ctx, "/api/author/search/search_book/v1", vals)
	if err != nil {
		return nil, err
	}
	return web.ParseSearch(raw)
}

func (s *App) handleWebAttach(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		MsToken string `json:"msToken"`
		ABogus  string `json:"a_bogus"`
		Cookie  string `json:"cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON", err)
		return
	}
	if req.MsToken == "" && req.ABogus == "" && req.Cookie == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "至少提供 msToken / a_bogus / cookie 之一"})
		return
	}
	s.web.Attach(req.MsToken, req.ABogus, req.Cookie)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.web.Status()})
}

func (s *App) handleWebStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.web.Status())
}

func (s *App) handlePrefetch(w http.ResponseWriter, r *http.Request) {
	if s.prefetch == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "预取服务未启用（未配置正文服务或签名服务）",
		})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}

	var req struct {
		BookID  string   `json:"bookId"`
		ItemID  string   `json:"itemId"`
		ItemIDs []string `json:"itemIds"`
		Block   bool     `json:"block"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体非法", err)
		return
	}
	if req.BookID == "" {
		req.BookID = s.bookID
	}
	if len(req.ItemIDs) > 0 {
		if req.BookID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "需要 bookId"})
			return
		}
		queued := s.prefetch.WarmItemIDs(req.BookID, req.ItemIDs)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"queued": queued,
			"status": s.prefetch.Status(),
		})
		return
	}
	if req.BookID == "" || req.ItemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "需要 bookId 与 itemId"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	book, err := s.api.BookInfo(ctx, req.BookID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "目录获取失败", err)
		return
	}
	idx := -1
	for i, ch := range book.Chapters {
		if ch.ItemID == req.ItemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "章节不在目录中"})
		return
	}

	s.prefetch.Request(req.BookID, book.Chapters[idx])
	s.prefetch.PrefetchAround(req.BookID, book.Chapters, idx)

	resp := map[string]any{
		"ok":       true,
		"index":    idx,
		"window":   s.prefetch.Window(),
		"status":   s.prefetch.Status(),
		"itemId":   req.ItemID,
		"bookName": book.Title,
	}
	if req.Block {
		e, werr := s.prefetch.WaitFor(ctx, req.ItemID, 90*time.Second)
		if werr != nil {
			resp["ready"] = false
			resp["error"] = werr.Error()
		} else {
			resp["ready"] = true
			resp["title"] = e.Title
			resp["length"] = e.WordCount
			resp["source"] = e.Source
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *App) handlePrefetchStatus(w http.ResponseWriter, r *http.Request) {
	if s.prefetch == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
		"status":  s.prefetch.Status(),
	})
}
