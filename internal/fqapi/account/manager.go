package account

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CookieHeader 浏览器把「仅当前浏览器保存」的番茄 Cookie 放在这个请求头里。
const CookieHeader = "X-FQ-Cookie"

const (
	modeBrowser = "browser"
	modeServer  = "server"
	poolIdleTTL = 24 * time.Hour
	poolMaxSize = 64
	qrIdleTTL   = 5 * time.Minute
)

// ModeProvider 返回当前番茄账号存储模式（"browser" 或 "server"）。
type ModeProvider interface {
	FanqieMode() string
}

// Manager 按设置管理服务端共享会话或浏览器临时会话池。
type Manager struct {
	modes  ModeProvider
	server *Account

	mu       sync.Mutex
	sessions map[string]*sessionEntry
	pending  map[string]*qrEntry
}

type sessionEntry struct {
	acct *Account
	used time.Time
}

type qrEntry struct {
	acct *Account
	used time.Time
}

// NewManager 创建番茄账号会话管理器。
func NewManager(server *Account, modes ModeProvider) *Manager {
	return &Manager{
		modes:    modes,
		server:   server,
		sessions: make(map[string]*sessionEntry),
		pending:  make(map[string]*qrEntry),
	}
}

// Mode 返回当前绑定方式。
func (m *Manager) Mode() string {
	if m == nil || m.modes == nil {
		return modeServer
	}
	return m.modes.FanqieMode()
}

// BrowserMode 是否为「仅当前浏览器保存」。
func (m *Manager) BrowserMode() bool {
	return m.Mode() == modeBrowser
}

// Server 返回服务端共享会话。
func (m *Manager) Server() *Account {
	return m.server
}

// Account 返回当前请求应使用的番茄账号；browser 模式下未带 Cookie 时返回 nil。
func (m *Manager) Account(ctx context.Context, r *http.Request) *Account {
	if !m.BrowserMode() {
		return m.server
	}
	return m.Session(ctx, r.Header.Get(CookieHeader))
}

// Session 按 Cookie 取浏览器会话。
func (m *Manager) Session(ctx context.Context, cookie string) *Account {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return nil
	}
	key := cookieKey(cookie)

	m.mu.Lock()
	if e, ok := m.sessions[key]; ok {
		e.used = time.Now()
		acct := e.acct
		m.mu.Unlock()
		return acct
	}
	m.mu.Unlock()

	acct := New("")
	if acct.AttachCookie(ctx, cookie) == nil {
		return nil
	}
	m.remember(key, acct)
	return acct
}

// NewLoginSession 为一次登录流程创建会话对象。
func (m *Manager) NewLoginSession() *Account {
	if !m.BrowserMode() {
		return m.server
	}
	return New("")
}

// Join 把登录成功的浏览器会话登记到内存池。
func (m *Manager) Join(acct *Account) {
	if acct == nil || !m.BrowserMode() {
		return
	}
	cookie := acct.Cookie()
	if cookie == "" {
		return
	}
	m.remember(cookieKey(cookie), acct)
}

// ResponseCookie 在 browser 模式下把 Cookie 返回给浏览器保存（server 模式返回空）。
func (m *Manager) ResponseCookie(acct *Account) string {
	if acct == nil || !m.BrowserMode() {
		return ""
	}
	return acct.Cookie()
}

// Drop 退出登录后清理内存中的浏览器会话。
func (m *Manager) Drop(cookie string) {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return
	}
	key := cookieKey(cookie)
	m.mu.Lock()
	delete(m.sessions, key)
	m.mu.Unlock()
}

// RememberQR 暂存扫码中的会话。
func (m *Manager) RememberQR(token string, acct *Account) {
	if token == "" || acct == nil || !m.BrowserMode() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	m.pending[token] = &qrEntry{acct: acct, used: time.Now()}
}

// QRSession 取回扫码中的会话。
func (m *Manager) QRSession(token string) *Account {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.pending[token]; ok {
		e.used = time.Now()
		return e.acct
	}
	return nil
}

// ForgetQR 扫码结束后清理暂存。
func (m *Manager) ForgetQR(token string) {
	m.mu.Lock()
	delete(m.pending, token)
	m.mu.Unlock()
}

func (m *Manager) remember(key string, acct *Account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[key] = &sessionEntry{acct: acct, used: time.Now()}
	m.sweepLocked()
}

func (m *Manager) sweepLocked() {
	now := time.Now()
	for key, e := range m.sessions {
		if now.Sub(e.used) > poolIdleTTL {
			delete(m.sessions, key)
		}
	}
	for key, e := range m.pending {
		if now.Sub(e.used) > qrIdleTTL {
			delete(m.pending, key)
		}
	}
	for len(m.sessions) > poolMaxSize {
		var oldestKey string
		var oldest time.Time
		for key, e := range m.sessions {
			if oldest.IsZero() || e.used.Before(oldest) {
				oldestKey, oldest = key, e.used
			}
		}
		if oldestKey == "" {
			break
		}
		delete(m.sessions, oldestKey)
	}
}

func cookieKey(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(sum[:])
}
