package webapp

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/account"
)

func (s *App) accountUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录番茄账号"})
}

func (s *App) accountFor(ctx context.Context, r *http.Request) *account.Account {
	acct := s.fanqie.Account(ctx, r)
	if acct == nil || !acct.LoggedIn() {
		return nil
	}
	return acct
}

func (s *App) handleAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	out := map[string]any{
		"mode":     s.fanqie.Mode(),
		"loggedIn": false,
	}
	if acct := s.accountFor(ctx, r); acct != nil {
		out = acct.Status()
		out["mode"] = s.fanqie.Mode()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *App) handleQRLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	acct := s.fanqie.NewLoginSession()
	qr, err := acct.StartQRLogin(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "获取二维码失败", err)
		return
	}
	s.fanqie.RememberQR(qr.Token, acct)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"token":    qr.Token,
		"image":    qr.Image,
		"text":     qr.Text,
		"expireAt": qr.Expire,
		"mode":     s.fanqie.Mode(),
	})
}

func (s *App) handleQRPoll(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 token"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	acct := s.fanqie.QRSession(token)
	if acct == nil {
		acct = s.fanqie.Account(ctx, r)
	}
	if acct == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"state":   "error",
			"message": "登录会话已失效，请重新获取二维码",
		})
		return
	}

	st, err := acct.PollQRLogin(ctx, token)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "查询扫码状态失败", err)
		return
	}

	if st.State == "confirmed" {
		user, ferr := acct.FinishQRLogin(ctx, st.Redirected)
		if ferr != nil {
			s.fanqie.ForgetQR(token)
			writeJSON(w, http.StatusOK, map[string]any{
				"state":   "error",
				"message": "扫码已确认，但未能建立会话，请重试或改用粘贴 Cookie",
				"detail":  ferr.Error(),
			})
			return
		}
		s.fanqie.ForgetQR(token)
		s.fanqie.Join(acct)
		s.logger.Printf("番茄账号已登录: %s（%s）", user.Name, s.fanqie.Mode())
		writeJSON(w, http.StatusOK, map[string]any{
			"state":   "success",
			"message": "登录成功：" + user.Name,
			"user":    user,
			"mode":    s.fanqie.Mode(),
			"cookie":  s.fanqie.ResponseCookie(acct),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"state":   st.State,
		"message": st.Message,
	})
}

func (s *App) handleCookieLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Cookie string `json:"cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON", err)
		return
	}
	if req.Cookie == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 cookie"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	acct := s.fanqie.NewLoginSession()
	user, err := acct.LoginWithCookie(ctx, req.Cookie)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Cookie 登录失败", err)
		return
	}
	s.fanqie.Join(acct)
	s.logger.Printf("番茄账号已登录: %s（%s）", user.Name, s.fanqie.Mode())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"user":   user,
		"mode":   s.fanqie.Mode(),
		"cookie": s.fanqie.ResponseCookie(acct),
	})
}

func (s *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	if s.fanqie.BrowserMode() {
		s.fanqie.Drop(r.Header.Get(account.CookieHeader))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": s.fanqie.Mode()})
		return
	}
	if err := s.fanqie.Server().Logout(); err != nil {
		writeErr(w, http.StatusInternalServerError, "退出登录失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": s.fanqie.Mode()})
}

func decodeLocalRecords(w http.ResponseWriter, r *http.Request) ([]account.LocalRecord, bool) {
	if r.Method == http.MethodGet {
		return nil, true
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 GET 和 POST"})
		return nil, false
	}
	var req struct {
		Local []account.LocalRecord `json:"local"`
	}
	if r.ContentLength == 0 {
		return nil, true
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON", err)
		return nil, false
	}
	return req.Local, true
}

func (s *App) handleShelf(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	locals, ok := decodeLocalRecords(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	acct := s.accountFor(ctx, r)
	if acct == nil {
		s.accountUnavailable(w)
		return
	}
	books, decisions, err := acct.VShelfWithLocal(ctx, locals)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":    "获取书架失败",
			"detail":   err.Error(),
			"loggedIn": acct.LoggedIn(),
		})
		return
	}
	s.decodeShelfBooks(books)
	writeJSON(w, http.StatusOK, map[string]any{"count": len(books), "books": books, "decisions": decisions})
}

func (s *App) handleShelfBook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 GET 和 POST"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	acct := s.accountFor(ctx, r)
	if acct == nil {
		s.accountUnavailable(w)
		return
	}
	bookID := r.URL.Query().Get("bookId")
	if r.Method == http.MethodPost {
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "application/json" {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "需要 JSON 请求"})
			return
		}
		var req struct {
			BookID string `json:"bookId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "书籍请求无效"})
			return
		}
		bookID = req.BookID
	}
	if id, err := strconv.ParseUint(bookID, 10, 64); err != nil || id == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "书籍 ID 无效"})
		return
	}
	if r.Method == http.MethodPost {
		if err := acct.AddShelfBook(ctx, bookID); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "加入书架失败，请重试"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"added": true})
		return
	}
	added, err := acct.HasShelfBook(ctx, bookID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "无法查看书架状态"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"added": added})
}

func (s *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	locals, ok := decodeLocalRecords(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	acct := s.accountFor(ctx, r)
	if acct == nil {
		s.accountUnavailable(w)
		return
	}
	books, decisions, err := acct.ReadHistoryWithLocal(ctx, locals)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "获取阅读历史失败"})
		return
	}
	s.decodeShelfBooks(books)
	writeJSON(w, http.StatusOK, map[string]any{"count": len(books), "books": books, "decisions": decisions})
}

func (s *App) decodeShelfBooks(books []account.ShelfBook) {
	for i := range books {
		books[i].Title = s.decode(books[i].Title)
		books[i].Author = s.decode(books[i].Author)
		books[i].ChapterTitle = s.decode(books[i].ChapterTitle)
	}
}

func (s *App) handleProgress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	acct := s.accountFor(ctx, r)
	if acct == nil {
		if r.Method == http.MethodPost {
			s.accountUnavailable(w)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"count": 0, "progress": []account.Progress{}, "loggedIn": false,
			"mode": s.fanqie.Mode(),
		})
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			BookID        string `json:"bookId"`
			ItemID        string `json:"itemId"`
			Order         int    `json:"order"`
			ReadTimestamp int64  `json:"readTimestamp"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON", err)
			return
		}
		if err := acct.UpdateProgressAt(ctx, req.BookID, req.ItemID, req.Order, req.ReadTimestamp); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":  "进度上报失败",
				"detail": err.Error(),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	list, err := acct.ReadProgress(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":    "读取进度失败",
			"detail":   err.Error(),
			"loggedIn": acct.LoggedIn(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(list), "progress": list})
}
