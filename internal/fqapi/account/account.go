package account

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	baseWeb        = "https://fanqienovel.com"
	browserUA      = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	passportAID    = "2503"
	passportNext   = "https://fanqienovel.com/"
	userInfoPath   = "/api/user/info/v2"
	shelfInfoPath  = "/reading/bookapi/bookshelf/info/v:version/"
	shelfAddPath   = "/reading/bookapi/bookshelf/add/v:version"
	progressPath   = "/api/reader/book/progress"
	updateProgPath = "/api/reader/book/update_progress"
)

// APIError 表示番茄账号接口返回的异常。
type APIError struct {
	Status int
	Body   string
	Msg    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("fqapi/account: %s (status=%d body=%.200s)", e.Msg, e.Status, e.Body)
}

// UserInfo 账号基本信息。
type UserInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar"`
	IsVip  bool   `json:"isVip"`
}

// ShelfBook 书架条目。
type ShelfBook struct {
	BookID        string `json:"bookId"`
	Title         string `json:"title"`
	Author        string `json:"author"`
	Cover         string `json:"cover"`
	ChapterTitle  string `json:"chapterTitle"`
	LastReadItem  string `json:"lastReadItemId"`
	SerialCount   int    `json:"serialCount"`
	CreationState string `json:"creationStatus"`
	ReadTimestamp int64  `json:"readTimestamp"`
}

// Progress 单本书的云端阅读进度。
type Progress struct {
	BookID        string `json:"bookId"`
	ItemID        string `json:"itemId"`
	ReadTimestamp int64  `json:"readTimestamp"`
}

// Account 管理番茄账号会话，支持持久化到磁盘或纯内存模式。
type Account struct {
	mu        sync.RWMutex
	client    *http.Client
	jar       *cookiejar.Jar
	user      *UserInfo
	storePath string
	baseURL   string
	ua        string
	lastErr   string
}

// New 创建账号管理器。storePath 为空则不持久化。
func New(storePath string) *Account {
	jar, _ := cookiejar.New(nil)
	return &Account{
		jar:       jar,
		storePath: storePath,
		baseURL:   baseWeb,
		client:    &http.Client{Timeout: 25 * time.Second, Jar: jar},
		ua:        browserUA,
	}
}

func (a *Account) endpoint(p string) string {
	base := a.baseURL
	if base == "" {
		base = baseWeb
	}
	return base + p
}

type savedSession struct {
	User   *UserInfo `json:"user"`
	Domain string    `json:"domain"`
	Cookie string    `json:"cookie"`
}

// RestoreSaved 仅从磁盘同步恢复上次保存的 Cookie 与用户信息（不发起网络请求），
// 确保桌面端首帧渲染时即可识别已登录状态，避免与后台异步预热产生竞态。
func (a *Account) RestoreSaved() *UserInfo {
	sv, ok := a.readSavedSession()
	if !ok {
		return nil
	}
	a.setCookieHeader(sv.Cookie)
	if sv.User != nil && sv.User.ID != "" {
		a.mu.Lock()
		a.user = sv.User
		a.mu.Unlock()
		return sv.User
	}
	return nil
}

func (a *Account) readSavedSession() (savedSession, bool) {
	if a == nil || a.storePath == "" {
		return savedSession{}, false
	}
	raw, err := os.ReadFile(a.storePath)
	if err != nil {
		return savedSession{}, false
	}
	var sv savedSession
	if err := json.Unmarshal(raw, &sv); err != nil {
		return savedSession{}, false
	}
	sv.Cookie = cleanCookieRaw(sv.Cookie)
	if sv.Cookie == "" {
		return savedSession{}, false
	}
	return sv, true
}

// Load 从磁盘恢复并向上游校验会话；网络临时异常时保留本地已恢复的登录态，仅在上游明确返回未登录时清理。
func (a *Account) Load(ctx context.Context) *UserInfo {
	sv, ok := a.readSavedSession()
	if !ok {
		return nil
	}
	a.setCookieHeader(sv.Cookie)
	if a.User() == nil && sv.User != nil && sv.User.ID != "" {
		a.mu.Lock()
		a.user = sv.User
		a.mu.Unlock()
	}
	u, err := a.fetchUserInfo(ctx)
	if err != nil {
		// 启动时断网或瞬时超时：保留本地已恢复的账号信息与 Cookie
		return a.User()
	}
	if u == nil {
		// 上游明确返回未登录（Cookie 已过期失效），清理本地缓存
		_ = a.Logout()
		return nil
	}
	a.mu.Lock()
	a.user = u
	a.lastErr = ""
	a.mu.Unlock()
	_ = a.Save()
	return u
}

// AttachCookie 用外部提供的 Cookie 恢复会话（不读不写磁盘）。
func (a *Account) AttachCookie(ctx context.Context, raw string) *UserInfo {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	a.setCookieHeader(raw)
	u, err := a.fetchUserInfo(ctx)
	if err != nil || u == nil {
		return nil
	}
	a.mu.Lock()
	a.user = u
	a.mu.Unlock()
	return u
}

// Save 把当前会话写入磁盘。
func (a *Account) Save() error {
	if a.storePath == "" {
		return nil
	}
	a.mu.RLock()
	ck := a.cookieHeader()
	u := a.user
	a.mu.RUnlock()

	if ck == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a.storePath), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(savedSession{User: u, Domain: "fanqienovel.com", Cookie: ck}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.storePath, raw, 0o600)
}

// Logout 清除会话与本地存储。
func (a *Account) Logout() error {
	a.mu.Lock()
	a.jar, _ = cookiejar.New(nil)
	a.client.Jar = a.jar
	a.user = nil
	a.mu.Unlock()
	if a.storePath != "" {
		if err := os.Remove(a.storePath); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Status 返回当前账号状态。
func (a *Account) Status() map[string]any {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := map[string]any{
		"loggedIn":  a.user != nil,
		"lastError": a.lastErr,
	}
	if a.user != nil {
		out["user"] = a.user
	}
	return out
}

// User 返回已登录用户（未登录为 nil）。
func (a *Account) User() *UserInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.user
}

// LoggedIn 判断是否已登录。
func (a *Account) LoggedIn() bool {
	return a.User() != nil
}

// Cookie 返回当前会话 Cookie 串。
func (a *Account) Cookie() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cookieHeader()
}

func (a *Account) requireLogin() error {
	if !a.LoggedIn() {
		return fmt.Errorf("尚未登录番茄账号")
	}
	return nil
}

func (a *Account) cookieHeader() string {
	u, _ := url.Parse(baseWeb + "/")
	var parts []string
	for _, c := range a.jar.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func cleanCookieRaw(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "cookie:") {
		raw = strings.TrimSpace(raw[7:])
	}
	raw = strings.ReplaceAll(raw, "\r", "")
	raw = strings.ReplaceAll(raw, "\n", "; ")
	return strings.TrimSpace(raw)
}

func (a *Account) setCookieHeader(raw string) {
	raw = cleanCookieRaw(raw)
	u, _ := url.Parse(baseWeb + "/")
	var cs []*http.Cookie
	for _, seg := range strings.Split(raw, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		k, v, ok := strings.Cut(seg, "=")
		if !ok {
			continue
		}
		cs = append(cs, &http.Cookie{Name: strings.TrimSpace(k), Value: strings.TrimSpace(v), Path: "/"})
	}
	if len(cs) > 0 {
		a.jar.SetCookies(u, cs)
	}
}

func (a *Account) do(req *http.Request) ([]byte, int, error) {
	req.Header.Set("User-Agent", a.ua)
	req.Header.Set("Referer", baseWeb+"/")
	req.Header.Set("Origin", baseWeb)
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := a.client.Do(req)
	if err != nil {
		a.setErr(err.Error())
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, nil
}

func (a *Account) get(ctx context.Context, fullURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, 0, err
	}
	return a.do(req)
}

func (a *Account) postJSON(ctx context.Context, fullURL string, body any) ([]byte, int, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, strings.NewReader(string(buf)))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	return a.do(req)
}

func (a *Account) setErr(s string) {
	a.mu.Lock()
	a.lastErr = s
	a.mu.Unlock()
}

func (a *Account) fetchUserInfo(ctx context.Context) (*UserInfo, error) {
	raw, status, err := a.get(ctx, baseWeb+userInfoPath)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "未登录"}
	}
	var jr struct {
		Data struct {
			ID     json.Number `json:"id"`
			Name   string      `json:"name"`
			Avatar string      `json:"avatar"`
			IsVip  bool        `json:"isVip"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "用户信息解析失败"}
	}
	id, _ := jr.Data.ID.Int64()
	if id <= 1 {
		return nil, nil
	}
	return &UserInfo{
		ID:     jr.Data.ID.String(),
		Name:   jr.Data.Name,
		Avatar: jr.Data.Avatar,
		IsVip:  jr.Data.IsVip,
	}, nil
}

func appQuery() url.Values {
	return url.Values{
		"aid":                 {"1967"},
		"app_name":            {"novelapp"},
		"version_code":        {"57700"},
		"update_version_code": {"57700"},
		"device_platform":     {"web"},
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func numToInt64(n json.Number) int64 {
	if n == "" {
		return 0
	}
	if v, err := n.Int64(); err == nil {
		return v
	}
	if f, err := n.Float64(); err == nil {
		return int64(f)
	}
	return 0
}
