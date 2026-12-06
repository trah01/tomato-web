package prefetch

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/web"
	"github.com/local/fanqieweb/internal/resilience"
)

const (
	defaultBatch        = 15
	defaultDelay        = 1200 * time.Millisecond
	urgentMaxDelay      = 250 * time.Millisecond
	defaultMaxEntries   = 300
	failedRetryCooldown = 30 * time.Second

	rateLimitInitialCooldown = 30 * time.Second
	rateLimitMaxCooldown     = 10 * time.Minute
)

// ChapterFetcher 抽象单章与批量取数能力，便于测试与替换实现。
type ChapterFetcher interface {
	Fetch(ctx context.Context, bookID, itemID string) (content string, source string, err error)
	FetchBatch(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error)
}

// Entry 是缓存中的单章记录。
type Entry struct {
	BookID    string
	ItemID    string
	Title     string
	Content   string
	Index     int
	WordCount int
	Source    string
	Err       string
	FailedAt  time.Time
	Ready     bool
}

type job struct {
	bookID string
	chs    []web.ChapterMeta
	urgent bool
}

// Options 配置取章缓存。
type Options struct {
	Window     int           // 前后各取几章，0 表示只取当前章
	Workers    int           // 并发抓取数（建议 1）
	Delay      time.Duration // 两次请求之间最小间隔
	Batch      int           // 单次批量请求最多几章
	MaxEntries int           // 缓存上限
	Logger     func(format string, args ...any)
	Now        func() time.Time
}

// Cache 是按需取章的 LRU 正文缓存，具备事件驱动等待、渐进式风控冷却与优雅关闭能力。
type Cache struct {
	source  *fqapi.ChapterSource
	fetcher ChapterFetcher
	now     func() time.Time

	mu            sync.RWMutex
	cache         map[string]*Entry
	inFlight      map[string]bool
	waiters       map[string]chan struct{}
	order         []string
	cooldownUntil time.Time
	rateBackoff   *resilience.Backoff

	urgent     chan job
	bg         chan job
	workers    int
	delay      time.Duration
	window     int
	batch      int
	maxEntries int
	nextTurn   time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	logger func(format string, args ...any)
}

// New 创建取章缓存并启动后台工作协程。
func New(local *fqapi.Client, decoder interface{ Decode(string) string }, opt Options) *Cache {
	src := fqapi.NewChapterSource(local, decoder)
	c := newWithFetcher(src, opt)
	c.source = src
	return c
}

func newWithFetcher(fetcher ChapterFetcher, opt Options) *Cache {
	if opt.Workers <= 0 {
		opt.Workers = 1
	}
	if opt.Delay <= 0 {
		opt.Delay = defaultDelay
	}
	if opt.Batch <= 0 {
		opt.Batch = defaultBatch
	}
	if opt.MaxEntries <= 0 {
		opt.MaxEntries = defaultMaxEntries
	}
	logf := opt.Logger
	if logf == nil {
		logf = func(string, ...any) {}
	}
	nowFn := opt.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())
	c := &Cache{
		fetcher:     fetcher,
		now:         nowFn,
		cache:       make(map[string]*Entry),
		inFlight:    make(map[string]bool),
		waiters:     make(map[string]chan struct{}),
		rateBackoff: resilience.NewBackoff(rateLimitInitialCooldown, rateLimitMaxCooldown, 2),
		urgent:      make(chan job, 64),
		bg:          make(chan job, 256),
		workers:     opt.Workers,
		delay:       opt.Delay,
		window:      opt.Window,
		batch:       opt.Batch,
		maxEntries:  opt.MaxEntries,
		ctx:         ctx,
		cancel:      cancel,
		logger:      logf,
	}
	for i := 0; i < c.workers; i++ {
		c.wg.Add(1)
		go c.worker()
	}
	return c
}

// Close 停止后台抓取协程并唤醒所有等待中的请求。
func (c *Cache) Close() {
	if c == nil {
		return
	}
	c.cancel()
	c.wg.Wait()

	c.mu.Lock()
	for id, ch := range c.waiters {
		close(ch)
		delete(c.waiters, id)
	}
	clear(c.inFlight)
	c.mu.Unlock()
}

// SetNovel 挂上 unidbg 正文服务通道（非严格模式）；传 nil 取消。
func (c *Cache) SetNovel(n *fqapi.NovelService) {
	if c.source != nil {
		c.source.SetNovel(n)
	}
}

// SetNovelMode 运行时热更新 unidbg 正文服务及是否仅走远程模式。
func (c *Cache) SetNovelMode(n *fqapi.NovelService, strict bool) {
	if c.source != nil {
		c.source.SetNovelMode(n, strict)
	}
}

// SetWindow 运行时调整预取窗口。
func (c *Cache) SetWindow(n int) {
	if n < 0 {
		n = 0
	}
	c.mu.Lock()
	c.window = n
	c.mu.Unlock()
}

// Window 返回当前窗口大小。
func (c *Cache) Window() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.window
}

// Batch 返回单次批量请求的章数上限。
func (c *Cache) Batch() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.batch
}

// Request 请求某一章：已缓存立即返回 ready=true；否则入队由 WaitFor 事件等待。
func (c *Cache) Request(bookID string, ch web.ChapterMeta) (entry *Entry, ready bool) {
	return c.RequestWithNeighbors(bookID, ch, nil)
}

// RequestWithNeighbors 请求目标章并顺带将紧随其后的未缓存章节合并为单次批量请求，杜绝逐章碎请求。
func (c *Cache) RequestWithNeighbors(bookID string, ch web.ChapterMeta, upcoming []web.ChapterMeta) (entry *Entry, ready bool) {
	key := ch.ItemID
	now := c.now()

	c.mu.Lock()
	e, exists := c.cache[key]
	if exists && e.Ready {
		c.touchLocked(key)
		c.mu.Unlock()
		return e, true
	}
	if exists && e.Err != "" && now.Sub(e.FailedAt) < failedRetryCooldown {
		c.mu.Unlock()
		return e, false
	}
	if now.Before(c.cooldownUntil) {
		c.mu.Unlock()
		return e, false
	}

	batch := c.batch
	if batch < 1 {
		batch = 1
	}
	chs := make([]web.ChapterMeta, 0, batch)
	if !c.inFlight[key] {
		c.markInFlightLocked(key)
		chs = append(chs, ch)
		for _, next := range upcoming {
			if len(chs) >= batch {
				break
			}
			if next.ItemID == "" || next.ItemID == key || c.inFlight[next.ItemID] {
				continue
			}
			if ne, ok := c.cache[next.ItemID]; ok && ne.Ready {
				continue
			}
			c.markInFlightLocked(next.ItemID)
			chs = append(chs, next)
		}
	}
	c.mu.Unlock()

	if len(chs) > 0 {
		c.enqueue(job{bookID: bookID, chs: chs, urgent: true})
	}
	return e, false
}

// WarmNext 把从 fromIdx 开始的 count 章按批量上限拆组，后台合并预取。
func (c *Cache) WarmNext(bookID string, chapters []web.ChapterMeta, fromIdx, count int) int {
	if c.Paused() {
		return 0
	}
	batch := c.Batch()
	if count <= 0 {
		count = batch
	}
	picked := make([]web.ChapterMeta, 0, count)
	c.mu.Lock()
	for i := fromIdx; i < len(chapters) && len(picked) < count; i++ {
		if i < 0 {
			continue
		}
		id := chapters[i].ItemID
		if e, ok := c.cache[id]; ok && e.Ready {
			continue
		}
		if c.inFlight[id] {
			continue
		}
		c.markInFlightLocked(id)
		picked = append(picked, chapters[i])
	}
	c.mu.Unlock()
	if len(picked) == 0 {
		return 0
	}
	total := len(picked)
	for len(picked) > 0 {
		n := min(batch, len(picked))
		c.enqueue(job{bookID: bookID, chs: picked[:n]})
		picked = picked[n:]
	}
	return total
}

// WarmItemIDs 按 itemId 列表批量预取。
func (c *Cache) WarmItemIDs(bookID string, itemIDs []string) int {
	chs := make([]web.ChapterMeta, 0, len(itemIDs))
	for _, id := range itemIDs {
		if id != "" {
			chs = append(chs, web.ChapterMeta{ItemID: id})
		}
	}
	return c.WarmNext(bookID, chs, 0, len(chs))
}

// PrefetchAround 取当前章前后 window 章。
func (c *Cache) PrefetchAround(bookID string, chapters []web.ChapterMeta, currentIdx int) {
	if c.Paused() {
		return
	}
	w := c.Window()
	lo := max(0, currentIdx-w)
	hi := min(len(chapters)-1, currentIdx+w)

	order := make([]int, 0, hi-lo+1)
	for d := 0; d <= w; d++ {
		if currentIdx+d <= hi {
			order = append(order, currentIdx+d)
		}
		if currentIdx-d >= lo && d > 0 {
			order = append(order, currentIdx-d)
		}
	}

	picked := make([]web.ChapterMeta, 0, len(order))
	c.mu.Lock()
	for _, i := range order {
		if i < 0 || i >= len(chapters) {
			continue
		}
		ch := chapters[i]
		if e, ok := c.cache[ch.ItemID]; ok && e.Ready {
			continue
		}
		if c.inFlight[ch.ItemID] {
			continue
		}
		c.markInFlightLocked(ch.ItemID)
		picked = append(picked, ch)
	}
	c.mu.Unlock()

	batch := c.Batch()
	for len(picked) > 0 {
		n := min(batch, len(picked))
		c.enqueue(job{bookID: bookID, chs: picked[:n]})
		picked = picked[n:]
	}
}

// WaitFor 基于事件通道等待某一章就绪（零轮询延迟）。
func (c *Cache) WaitFor(ctx context.Context, itemID string, timeout time.Duration) (*Entry, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		c.mu.RLock()
		e, ok := c.cache[itemID]
		waitCh := c.waiters[itemID]
		queued := c.inFlight[itemID]
		cooling := c.now().Before(c.cooldownUntil)
		c.mu.RUnlock()

		if ok && e.Ready {
			return e, nil
		}
		if ok && e.Err != "" && !queued {
			return e, errors.New(e.Err)
		}
		if !queued || waitCh == nil {
			if cooling {
				return e, errors.New("番茄风控冷却中，请稍后再试")
			}
			return e, errors.New("章节未进入取章队列")
		}

		select {
		case <-ctx.Done():
			return e, ctx.Err()
		case <-timer.C:
			return e, errors.New("等待章节超时")
		case <-waitCh:
			// 任务完成或释放，回到循环顶部读取最终结果。
		}
	}
}

// Paused 报告取章是否处于限流冷却期。
func (c *Cache) Paused() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now().Before(c.cooldownUntil)
}

// ResetRateLimit 解除限流冷却、重置渐进退避并清除失败缓存，让下一次访问立即重试。
func (c *Cache) ResetRateLimit() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cooldownUntil = time.Time{}
	c.rateBackoff.Reset()
	for _, e := range c.cache {
		if e.Err != "" {
			e.Err = ""
			e.FailedAt = time.Time{}
		}
	}
}

// Status 返回缓存概况与冷却状态。
func (c *Cache) Status() map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ready, failed := 0, 0
	for _, e := range c.cache {
		if e.Ready {
			ready++
		} else if e.Err != "" {
			failed++
		}
	}
	remain := int64(0)
	if left := c.cooldownUntil.Sub(c.now()); left > 0 {
		remain = int64((left + time.Second - 1) / time.Second)
	}
	return map[string]any{
		"ready":           ready,
		"failed":          failed,
		"inflight":        len(c.inFlight),
		"total":           len(c.cache),
		"window":          c.window,
		"batch":           c.batch,
		"workers":         c.workers,
		"delayMs":         c.delay.Milliseconds(),
		"rateLimited":     remain > 0,
		"cooldownSeconds": remain,
		"backoffStep":     c.rateBackoff.Step(),
	}
}
