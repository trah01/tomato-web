package prefetch

import (
	"context"
	"time"

	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/codec"
	"github.com/local/fanqieweb/internal/fqapi/web"
	"github.com/local/fanqieweb/internal/resilience"
)

func (c *Cache) enqueue(j job) {
	q := c.bg
	if j.urgent {
		q = c.urgent
	}
	select {
	case q <- j:
	default:
		// 队列满时释放所有章节的 inFlight 与等待者，避免调用方永久挂起。
		c.release(j.chs)
	}
}

func (c *Cache) worker() {
	defer c.wg.Done()
	for {
		// 优先消费前台 urgent 章节，确保点章/跳章不被后台预取阻塞。
		select {
		case <-c.ctx.Done():
			return
		case j := <-c.urgent:
			c.process(j)
			continue
		default:
		}
		select {
		case <-c.ctx.Done():
			return
		case j := <-c.urgent:
			c.process(j)
		case j := <-c.bg:
			c.process(j)
		}
	}
}

func (c *Cache) process(j job) {
	todo := make([]web.ChapterMeta, 0, len(j.chs))
	alreadyReady := make([]web.ChapterMeta, 0)

	c.mu.RLock()
	for _, ch := range j.chs {
		if e, ok := c.cache[ch.ItemID]; ok && e.Ready {
			alreadyReady = append(alreadyReady, ch)
			continue
		}
		todo = append(todo, ch)
	}
	c.mu.RUnlock()

	// 修正旧版 release(todo) 遗漏已就绪章节导致 inFlight 泄漏的 bug。
	if len(alreadyReady) > 0 {
		c.release(alreadyReady)
	}
	if len(todo) == 0 {
		return
	}

	if c.Paused() {
		for _, ch := range todo {
			c.markFailed(ch.ItemID, "番茄风控冷却中，稍后重试")
		}
		return
	}

	if len(todo) > 1 {
		ids := make([]string, 0, len(todo))
		for _, ch := range todo {
			ids = append(ids, ch.ItemID)
		}
		if !c.waitTurn(j.urgent) {
			c.release(todo)
			return
		}
		ctx, cancel := context.WithTimeout(c.ctx, 90*time.Second)
		got, batchSource, err := c.fetcher.FetchBatch(ctx, j.bookID, ids)
		cancel()

		if err != nil {
			if fqapi.ShouldGlobalCooldown(err) {
				c.coolDown()
			} else {
				c.logger("✗ 批量取章失败（%d 章）: %v", len(todo), err)
			}
		}
		pending := make([]web.ChapterMeta, 0, len(todo))
		for _, ch := range todo {
			if text, ok := got[ch.ItemID]; ok {
				c.finish(j.bookID, ch, text, batchSource, nil)
			} else {
				pending = append(pending, ch)
			}
		}
		if len(pending) == 0 {
			return
		}
		if !j.urgent {
			// 后台批量预取失败严禁拆成逐章请求风暴，直接标记失败唤醒等待者。
			reason := "后台批量预取未返回正文"
			if err != nil {
				reason = err.Error()
			}
			for _, ch := range pending {
				c.markFailed(ch.ItemID, reason)
			}
			return
		}
		// 前台合并批量请求若缺失首章（如免费章需走网页兜底），仅对首章做 1 次单章补救，顺带预取的尾章直接释放。
		primaryID := j.chs[0].ItemID
		var primary *web.ChapterMeta
		tail := make([]web.ChapterMeta, 0, len(pending))
		for i := range pending {
			if pending[i].ItemID == primaryID && primary == nil {
				primary = &pending[i]
			} else {
				tail = append(tail, pending[i])
			}
		}
		if len(tail) > 0 {
			c.release(tail)
		}
		if primary == nil {
			return
		}
		if err != nil && fqapi.IsRateLimited(err) {
			c.markFailed(primary.ItemID, err.Error())
			return
		}
		todo = []web.ChapterMeta{*primary}
	}

	for _, ch := range todo {
		if c.ctx.Err() != nil {
			c.release([]web.ChapterMeta{ch})
			continue
		}
		if c.Paused() {
			c.markFailed(ch.ItemID, "番茄风控冷却中，稍后重试")
			continue
		}
		c.fetchSingle(j.bookID, ch, j.urgent)
	}
}

func (c *Cache) fetchSingle(bookID string, ch web.ChapterMeta, urgent bool) {
	if !c.waitTurn(urgent) {
		c.release([]web.ChapterMeta{ch})
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 90*time.Second)
	defer cancel()

	content, source, err := c.fetcher.Fetch(ctx, bookID, ch.ItemID)
	c.finish(bookID, ch, content, source, err)
}

func (c *Cache) finish(bookID string, ch web.ChapterMeta, content, source string, err error) {
	if err != nil && fqapi.ShouldGlobalCooldown(err) {
		c.coolDown()
	}
	if err == nil {
		content = fqapi.StripTitlePrefix(ch.Title, content)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry := &Entry{
		BookID: bookID,
		ItemID: ch.ItemID,
		Title:  ch.Title,
		Index:  ch.Index,
		Source: source,
	}
	if err != nil {
		entry.Err = err.Error()
		entry.FailedAt = c.now()
		c.logger("✗ 取章失败 %s: %v", ch.Title, err)
	} else {
		entry.Content = content
		entry.Ready = true
		entry.WordCount = len([]rune(content))
		// 任意一章成功后重置渐进风控退避档位。
		c.rateBackoff.Reset()
		c.logger("✓ 取章完成 %s (%s, %d 字)", ch.Title, source, entry.WordCount)
	}
	c.cache[ch.ItemID] = entry
	c.clearInFlightLocked(ch.ItemID)
	c.touchLocked(ch.ItemID)
	c.evictLocked()
}

func (c *Cache) release(chs []web.ChapterMeta) {
	c.mu.Lock()
	for _, ch := range chs {
		c.clearInFlightLocked(ch.ItemID)
	}
	c.mu.Unlock()
}

func (c *Cache) markFailed(itemID, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.cache[itemID]
	if entry == nil {
		entry = &Entry{ItemID: itemID}
		c.cache[itemID] = entry
	}
	entry.Err = reason
	entry.FailedAt = c.now()
	c.clearInFlightLocked(itemID)
	c.touchLocked(itemID)
	c.evictLocked()
}

func (c *Cache) markInFlightLocked(itemID string) {
	c.inFlight[itemID] = true
	if _, ok := c.waiters[itemID]; !ok {
		c.waiters[itemID] = make(chan struct{})
	}
}

func (c *Cache) clearInFlightLocked(itemID string) {
	delete(c.inFlight, itemID)
	if ch, ok := c.waiters[itemID]; ok {
		close(ch)
		delete(c.waiters, itemID)
	}
}

func (c *Cache) waitTurn(urgent bool) bool {
	step := c.delay
	if urgent && step > urgentMaxDelay {
		step = urgentMaxDelay
	}
	if step <= 0 {
		return c.ctx.Err() == nil
	}

	c.mu.Lock()
	now := c.now()
	var wait time.Duration
	if c.nextTurn.After(now) {
		wait = c.nextTurn.Sub(now)
		if urgent && wait > urgentMaxDelay {
			// 前台紧急章最多等 urgentMaxDelay，避免被后台预取节流拖慢首屏。
			wait = urgentMaxDelay
		}
	}
	if !urgent && step >= 200*time.Millisecond {
		step += time.Duration(codec.RandInt(350)) * time.Millisecond
	}
	slotEnd := now.Add(wait).Add(step)
	if slotEnd.After(c.nextTurn) {
		c.nextTurn = slotEnd
	}
	c.mu.Unlock()

	if wait > 0 {
		if err := resilience.SleepContext(c.ctx, wait); err != nil {
			return false
		}
	}
	return true
}

// coolDown 按指数退避进入冷却（30s → 1m → 2m → 4m → 8m → 10m），避免首次抖动即锁死 10 分钟。
func (c *Cache) coolDown() {
	c.mu.Lock()
	dur := c.rateBackoff.Next()
	until := c.now().Add(dur)
	if until.After(c.cooldownUntil) {
		c.cooldownUntil = until
	}
	c.mu.Unlock()
	c.logger("⚠ 命中全池/IP 级风控限流，取章暂停 %s", dur)
}

func (c *Cache) touchLocked(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append([]string{key}, c.order...)
}

// evictLocked 淘汰超出上限的最久未用条目（同时回收已过期失败项，防止内存泄漏）。
func (c *Cache) evictLocked() {
	for len(c.order) > c.maxEntries {
		oldest := c.order[len(c.order)-1]
		c.order = c.order[:len(c.order)-1]
		if !c.inFlight[oldest] {
			delete(c.cache, oldest)
		}
	}
}
