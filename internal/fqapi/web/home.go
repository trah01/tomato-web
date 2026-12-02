package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/local/fanqieweb/internal/resilience"
)

// RecommendBook 是首页推荐位的一本书。
type RecommendBook struct {
	BookID   string `json:"bookId"`
	BookName string `json:"bookName"`
	Author   string `json:"author"`
	Abstract string `json:"abstract"`
	Category string `json:"category"`
	Thumb    string `json:"thumb"`
}

// RecentUpdate 是最近更新的一章。
type RecentUpdate struct {
	BookID     string `json:"bookId"`
	BookName   string `json:"bookName"`
	ItemID     string `json:"itemId"`
	Chapter    string `json:"chapter"`
	Category   string `json:"category"`
	Author     string `json:"author"`
	UpdateTime int64  `json:"updateTime"`
}

// HomeData 是首页聚合数据。
type HomeData struct {
	Recommends []RecommendBook `json:"recommends"`
	RankTop    []RankBook      `json:"rankTop"`
	RankName   string          `json:"rankName"`
	Recents    []RecentUpdate  `json:"recents"`
	FetchedAt  string          `json:"fetchedAt"`
}

const (
	defaultHomeRefreshInterval = time.Hour
	defaultHomeRetryInitial    = 5 * time.Second
	defaultHomeRetryMax        = 5 * time.Minute
)

type cachedEntry struct {
	ready chan struct{}
	mu    sync.RWMutex
	raw   []byte
	err   error
}

// Client 负责网页端公开免签接口（首页/榜单/目录/详情/搜索）及可优雅关闭的后台刷新缓存。
type Client struct {
	http            *http.Client
	baseURL         string
	refreshInterval time.Duration
	retryInitial    time.Duration
	retryMax        time.Duration

	mu      sync.RWMutex
	cookie  string
	entries sync.Map

	ctx    context.Context
	cancel context.CancelFunc
}

// NewClient 创建网页端公开数据客户端。
func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{
		http:            httpClient,
		baseURL:         BaseURL,
		refreshInterval: defaultHomeRefreshInterval,
		retryInitial:    defaultHomeRetryInitial,
		retryMax:        defaultHomeRetryMax,
		ctx:             ctx,
		cancel:          cancel,
	}
}

// Close 停止所有首页缓存的后台刷新协程。
func (c *Client) Close() {
	if c != nil && c.cancel != nil {
		c.cancel()
	}
}

// SetCookie 设置网页端可选 Cookie。
func (c *Client) SetCookie(ck string) {
	c.mu.Lock()
	c.cookie = ck
	c.mu.Unlock()
}

// Cookie 返回当前网页端 Cookie。
func (c *Client) Cookie() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cookie
}

func (e *cachedEntry) update(raw []byte, err error) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.raw, e.err = raw, nil
		return true
	}
	if e.raw == nil {
		e.err = err
	}
	return false
}

func webGetJSON[T any](c *Client, ctx context.Context, path string, q url.Values, cache bool, v *T) error {
	u := c.baseURL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	if !cache {
		raw, err := c.fetchWebJSON(ctx, u)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, v)
	}

	val, exists := c.entries.LoadOrStore(u, &cachedEntry{ready: make(chan struct{})})
	entry := val.(*cachedEntry)
	if !exists {
		go c.runCacheLoop(entry, func(fetchCtx context.Context) ([]byte, error) {
			raw, err := c.fetchWebJSON(fetchCtx, u)
			if err != nil {
				return nil, err
			}
			var parsed T
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return nil, err
			}
			return raw, nil
		})
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-entry.ready:
	}
	entry.mu.RLock()
	raw, err := entry.raw, entry.err
	entry.mu.RUnlock()
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func (c *Client) runCacheLoop(entry *cachedEntry, fetch func(context.Context) ([]byte, error)) {
	backoff := resilience.NewBackoff(c.retryInitial, c.retryMax, 2)

	doFetch := func() bool {
		reqCtx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
		raw, err := fetch(reqCtx)
		cancel()
		return entry.update(raw, err)
	}

	ok := doFetch()
	close(entry.ready)

	for {
		wait := c.refreshInterval
		if ok {
			backoff.Reset()
		} else {
			wait = backoff.Next()
		}
		if err := resilience.SleepContext(c.ctx, wait); err != nil {
			return
		}
		ok = doFetch()
	}
}

func (c *Client) fetchWebJSON(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", BrowserUA)
	req.Header.Set("Referer", c.baseURL+"/")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Msg: "首页接口返回异常状态"}
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Code == nil || *envelope.Code != 0 {
		return nil, &APIError{Status: resp.StatusCode, Msg: "首页接口返回异常数据"}
	}
	return raw, nil
}

// FetchRecommend 首页推荐位。
func (c *Client) FetchRecommend(ctx context.Context) ([]RecommendBook, error) {
	var jr struct {
		Data struct {
			List []struct {
				BookID   string `json:"bookId"`
				ThumbURI string `json:"thumbUri"`
				BookName string `json:"bookName"`
				Abstract string `json:"abstract"`
				Author   string `json:"author"`
				Category string `json:"category"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := webGetJSON(c, ctx, "/api/rank/recommend/list", nil, true, &jr); err != nil {
		return nil, err
	}
	out := make([]RecommendBook, 0, len(jr.Data.List))
	for _, b := range jr.Data.List {
		out = append(out, RecommendBook{
			BookID: b.BookID, BookName: b.BookName, Author: b.Author,
			Abstract: b.Abstract, Category: b.Category, Thumb: b.ThumbURI,
		})
	}
	return out, nil
}

// FetchRecentUpdate 最近更新列表。
func (c *Client) FetchRecentUpdate(ctx context.Context, limit int) ([]RecentUpdate, error) {
	if limit <= 0 {
		limit = 20
	}
	var jr struct {
		Data struct {
			Data []struct {
				BookName   string `json:"bookName"`
				ItemID     string `json:"itemId"`
				BookID     string `json:"bookId"`
				Title      string `json:"title"`
				Category   string `json:"category"`
				UpdateTime string `json:"updateTime"`
				Author     string `json:"author"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := webGetJSON(c, ctx, "/api/rank/recent/update/list", nil, true, &jr); err != nil {
		return nil, err
	}
	out := make([]RecentUpdate, 0, len(jr.Data.Data))
	for _, r := range jr.Data.Data {
		ts, _ := strconv.ParseInt(r.UpdateTime, 10, 64)
		out = append(out, RecentUpdate{
			BookID: r.BookID, BookName: r.BookName, ItemID: r.ItemID,
			Chapter: r.Title, Category: r.Category, Author: r.Author,
			UpdateTime: ts,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// FetchHome 并发拉取首页聚合数据（允许部分降级返回）。
func (c *Client) FetchHome(ctx context.Context) (*HomeData, error) {
	var (
		wg      sync.WaitGroup
		recs    []RecommendBook
		rank    []RankBook
		recents []RecentUpdate
		recErr  error
		rankErr error
		updErr  error
	)
	wg.Add(3)
	go func() { defer wg.Done(); recs, recErr = c.FetchRecommend(ctx) }()
	go func() { defer wg.Done(); rank, _, rankErr = c.FetchRank(ctx, 1, 1141, 2, 0, 12) }()
	go func() { defer wg.Done(); recents, updErr = c.FetchRecentUpdate(ctx, 20) }()
	wg.Wait()

	if recErr != nil && rankErr != nil && updErr != nil {
		return nil, fmt.Errorf("首页数据全部获取失败: %v / %v / %v", recErr, rankErr, updErr)
	}
	return &HomeData{
		Recommends: recs,
		RankTop:    rank,
		RankName:   "男频阅读榜 · 西方奇幻",
		Recents:    recents,
		FetchedAt:  time.Now().Format(time.RFC3339),
	}, nil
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

// TrimAbstract 截断简介。
func TrimAbstract(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
