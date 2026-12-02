package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// BaseURL 是番茄小说网页端根地址。
	BaseURL = "https://fanqienovel.com"
	// BrowserUA 是网页端请求共用的桌面浏览器 UA。
	BrowserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// APIError 表示网页端上游返回的异常。
type APIError struct {
	Status int
	Body   string
	Msg    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("fqapi/web: %s (status=%d body=%.200s)", e.Msg, e.Status, e.Body)
}

// Session 维护网页端会话（cookie + msToken + a_bogus），用于访问需要签名的网页搜索接口。
type Session struct {
	mu      sync.RWMutex
	client  *http.Client
	cookies string
	msToken string
	aBogus  string
	ua      string
	lastErr string
}

// NewSession 创建网页会话。
func NewSession(timeout time.Duration) *Session {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		Proxy:           http.ProxyFromEnvironment,
	}
	return &Session{
		client: &http.Client{
			Timeout:   timeout,
			Jar:       jar,
			Transport: tr,
		},
		ua: BrowserUA,
	}
}

// Warmup 访问首页获取会话 cookie。
func (w *Session) Warmup(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", w.ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := w.client.Do(req)
	if err != nil {
		w.setErr(err.Error())
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	u, _ := url.Parse(BaseURL + "/")
	var parts []string
	for _, c := range w.client.Jar.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	w.mu.Lock()
	w.cookies = strings.Join(parts, "; ")
	w.mu.Unlock()
	return nil
}

// Attach 注入浏览器侧提供的 msToken / a_bogus / cookie。
func (w *Session) Attach(msToken, aBogus, cookie string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if msToken != "" {
		w.msToken = msToken
	}
	if aBogus != "" {
		w.aBogus = aBogus
	}
	if cookie != "" {
		w.cookies = cookie
	}
}

// Status 返回会话状态。
func (w *Session) Status() map[string]any {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return map[string]any{
		"hasCookie":  w.cookies != "",
		"hasMsToken": w.msToken != "",
		"hasABogus":  w.aBogus != "",
		"lastError":  w.lastErr,
	}
}

func (w *Session) setErr(s string) {
	w.mu.Lock()
	w.lastErr = s
	w.mu.Unlock()
}

// Get 发起带会话签名的 GET 请求。
func (w *Session) Get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	w.mu.RLock()
	ms, ab, ck := w.msToken, w.aBogus, w.cookies
	w.mu.RUnlock()

	if ms == "" && ab == "" {
		return nil, fmt.Errorf("网页会话未注入 msToken/a_bogus，请先调用 /api/web/attach")
	}
	cloned := make(url.Values, len(query)+2)
	for k, v := range query {
		cloned[k] = append([]string(nil), v...)
	}
	cloned.Set("msToken", ms)
	if ab != "" {
		cloned.Set("a_bogus", ab)
	}

	u := BaseURL + path + "?" + cloned.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", w.ua)
	req.Header.Set("Referer", BaseURL+"/")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if ck != "" {
		req.Header.Set("Cookie", ck)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		w.setErr(err.Error())
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if len(raw) == 0 {
		msg := "网页接口返回空响应"
		w.setErr(msg)
		return nil, &APIError{Status: resp.StatusCode, Msg: msg}
	}
	var probe struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(raw, &probe); err == nil && probe.Code != 0 {
		w.setErr(fmt.Sprintf("业务错误 code=%d", probe.Code))
		return nil, &APIError{Status: resp.StatusCode, Body: string(raw), Msg: fmt.Sprintf("业务错误 code=%d", probe.Code)}
	}
	return raw, nil
}
