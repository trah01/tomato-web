package prefetch

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/local/fanqieweb/internal/fqapi"
	"github.com/local/fanqieweb/internal/fqapi/web"
)

type stubFetcher struct {
	fetchFn func(ctx context.Context, bookID, itemID string) (string, string, error)
	batchFn func(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error)
}

func (s *stubFetcher) Fetch(ctx context.Context, bookID, itemID string) (string, string, error) {
	return s.fetchFn(ctx, bookID, itemID)
}

func (s *stubFetcher) FetchBatch(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error) {
	if s.batchFn != nil {
		return s.batchFn(ctx, bookID, itemIDs)
	}
	return nil, "", errors.New("no batch")
}

func TestWaitForEventDrivenInstantWakeup(t *testing.T) {
	f := &stubFetcher{
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			time.Sleep(15 * time.Millisecond)
			return "章节正文内容", fqapi.SourcePureSign, nil
		},
	}
	c := newWithFetcher(f, Options{Delay: time.Millisecond})
	defer c.Close()

	_, ready := c.Request("b1", web.ChapterMeta{ItemID: "c1", Title: "第一章"})
	if ready {
		t.Fatal("首次请求不应直接命中缓存")
	}

	// 多个并发等待者应同时被事件通道唤醒，远快于旧版 150ms 轮询周期。
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := c.WaitFor(context.Background(), "c1", 2*time.Second)
			if err != nil || e == nil || e.Content != "章节正文内容" {
				t.Errorf("WaitFor 异常: e=%+v err=%v", e, err)
			}
		}()
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed > 120*time.Millisecond {
		t.Fatalf("事件驱动唤醒过慢: %s", elapsed)
	}
}

func TestAdaptiveRateLimitBackoffAndReset(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var mu sync.Mutex
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	failMode := true
	f := &stubFetcher{
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			mu.Lock()
			fail := failMode
			mu.Unlock()
			if fail {
				return "", "", &fqapi.SourceError{Reasons: []string{"风控限流"}, RateLimited: true}
			}
			return "恢复后的正文", fqapi.SourcePureSign, nil
		},
	}

	c := newWithFetcher(f, Options{Delay: time.Millisecond, Now: nowFn})
	defer c.Close()

	// 第一次触发风控：进入 30s 冷却（而不是旧版直接锁死 10 分钟）。
	c.Request("b1", web.ChapterMeta{ItemID: "c1"})
	if _, err := c.WaitFor(context.Background(), "c1", time.Second); err == nil {
		t.Fatal("风控应返回错误")
	}
	st := c.Status()
	if cd := st["cooldownSeconds"].(int64); cd != 30 {
		t.Fatalf("首次冷却 = %ds, 期望 30s", cd)
	}

	// 推进 31s 冷却结束，再次命中风控应升级为 60s。
	advance(31 * time.Second)
	c.Request("b1", web.ChapterMeta{ItemID: "c2"})
	if _, err := c.WaitFor(context.Background(), "c2", time.Second); err == nil {
		t.Fatal("第二次风控应返回错误")
	}
	if cd := c.Status()["cooldownSeconds"].(int64); cd != 60 {
		t.Fatalf("第二次冷却 = %ds, 期望 60s", cd)
	}

	// 手动重置冷却并恢复正常取数，退避档位归零。
	c.ResetRateLimit()
	mu.Lock()
	failMode = false
	mu.Unlock()

	c.Request("b1", web.ChapterMeta{ItemID: "c3"})
	e, err := c.WaitFor(context.Background(), "c3", time.Second)
	if err != nil || e.Content != "恢复后的正文" {
		t.Fatalf("恢复后应正常取数: e=%+v err=%v", e, err)
	}
	if step := c.Status()["backoffStep"].(int); step != 0 {
		t.Fatalf("成功后退避档位应归零, 实际 %d", step)
	}
}

func TestEvictRemovesFailedEntriesToo(t *testing.T) {
	f := &stubFetcher{
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			return "", "", errors.New("普通错误")
		},
	}
	c := newWithFetcher(f, Options{Delay: time.Millisecond, MaxEntries: 2})
	defer c.Close()

	for _, id := range []string{"c1", "c2", "c3"} {
		c.Request("b1", web.ChapterMeta{ItemID: id})
		_, _ = c.WaitFor(context.Background(), id, time.Second)
	}
	if total := c.Status()["total"].(int); total > 2 {
		t.Fatalf("失败条目未按上限淘汰，存在内存泄漏: total=%d", total)
	}
}

func TestUrgentRequestPreemptsBackgroundPrefetch(t *testing.T) {
	gate := make(chan struct{})
	firstStarted := make(chan struct{})
	var mu sync.Mutex
	var order []string

	f := &stubFetcher{
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			mu.Lock()
			order = append(order, itemID)
			mu.Unlock()
			if itemID == "bg1" {
				close(firstStarted)
				<-gate
			}
			return "content-" + itemID, fqapi.SourcePureSign, nil
		},
	}
	c := newWithFetcher(f, Options{Workers: 1, Delay: time.Millisecond, Batch: 1})
	defer c.Close()

	// 先压入 3 个后台单章任务：bg1 正在执行，bg2/bg3 排在 bg 队列里
	c.WarmItemIDs("b1", []string{"bg1", "bg2", "bg3"})
	<-firstStarted

	// 此时前台点开 urgent 章，放行 bg1 后，worker 应先执行 urgent 再执行 bg2/bg3
	c.Request("b1", web.ChapterMeta{ItemID: "urgent-now"})
	close(gate)

	e, err := c.WaitFor(context.Background(), "urgent-now", 2*time.Second)
	if err != nil || e.Content != "content-urgent-now" {
		t.Fatalf("urgent WaitFor 失败: e=%+v err=%v", e, err)
	}
	_, _ = c.WaitFor(context.Background(), "bg3", 2*time.Second)

	mu.Lock()
	defer mu.Unlock()
	if len(order) < 2 || order[0] != "bg1" || order[1] != "urgent-now" {
		t.Fatalf("前台紧急章应优先于排队的后台预取执行, 实际顺序=%v", order)
	}
}

func TestWarmItemIDsSplitsIntoBatches(t *testing.T) {
	var mu sync.Mutex
	var batches [][]string
	f := &stubFetcher{
		batchFn: func(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error) {
			cp := append([]string(nil), itemIDs...)
			mu.Lock()
			batches = append(batches, cp)
			mu.Unlock()
			out := make(map[string]string, len(itemIDs))
			for _, id := range itemIDs {
				out[id] = "text-" + id
			}
			return out, fqapi.SourceAppChannel, nil
		},
	}
	c := newWithFetcher(f, Options{Workers: 1, Delay: time.Millisecond, Batch: 3})
	defer c.Close()

	queued := c.WarmItemIDs("b1", []string{"c1", "c2", "c3", "c4", "c5", "c6"})
	if queued != 6 {
		t.Fatalf("WarmItemIDs queued=%d, want 6", queued)
	}
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5", "c6"} {
		e, err := c.WaitFor(context.Background(), id, 2*time.Second)
		if err != nil || e.Content != "text-"+id {
			t.Fatalf("WaitFor(%s) 失败: e=%+v err=%v", id, e, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batches) != 2 || len(batches[0]) != 3 || len(batches[1]) != 3 {
		t.Fatalf("6 章按 Batch=3 应拆分为 2 批各 3 章, 实际=%v", batches)
	}
}

func TestFailedBackgroundBatchDoesNotFanOutSingleFetches(t *testing.T) {
	var singleCalls int
	var mu sync.Mutex
	f := &stubFetcher{
		batchFn: func(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error) {
			return nil, "", errors.New("batch upstream error")
		},
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			mu.Lock()
			singleCalls++
			mu.Unlock()
			return "", "", errors.New("single upstream error")
		},
	}
	c := newWithFetcher(f, Options{Workers: 1, Delay: time.Millisecond, Batch: 5})
	defer c.Close()

	c.WarmItemIDs("b1", []string{"c1", "c2", "c3", "c4", "c5"})
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5"} {
		_, _ = c.WaitFor(context.Background(), id, time.Second)
	}
	mu.Lock()
	defer mu.Unlock()
	if singleCalls != 0 {
		t.Fatalf("后台批量预取失败不应拆成 %d 次逐章请求风暴，期望 0", singleCalls)
	}
}

func TestRequestWithNeighborsCoalescesIntoSingleBatchAndAvoidsPrematureCooldown(t *testing.T) {
	var batchIDs []string
	var singleCalls int
	f := &stubFetcher{
		batchFn: func(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error) {
			batchIDs = append([]string(nil), itemIDs...)
			out := make(map[string]string, len(itemIDs))
			for _, id := range itemIDs {
				out[id] = "正文-" + id
			}
			return out, fqapi.SourceAppChannel, nil
		},
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			singleCalls++
			return "", "", errors.New("unexpected single fetch")
		},
	}
	c := newWithFetcher(f, Options{Workers: 1, Delay: time.Millisecond, Batch: 4})
	defer c.Close()

	upcoming := []web.ChapterMeta{{ItemID: "c2"}, {ItemID: "c3"}, {ItemID: "c4"}, {ItemID: "c5"}}
	_, ready := c.RequestWithNeighbors("b1", web.ChapterMeta{ItemID: "c1"}, upcoming)
	if ready {
		t.Fatal("首次请求不应命中缓存")
	}
	e, err := c.WaitFor(context.Background(), "c1", time.Second)
	if err != nil || e.Content != "正文-c1" {
		t.Fatalf("WaitFor(c1) 失败: e=%+v err=%v", e, err)
	}
	if len(batchIDs) != 4 || singleCalls != 0 {
		t.Fatalf("点章应顺带合并为单次 4 章批量请求: batchIDs=%v singleCalls=%d", batchIDs, singleCalls)
	}
	if _, hit := c.Request("b1", web.ChapterMeta{ItemID: "c3"}); !hit {
		t.Fatal("顺带批量拉取的后续章节 c3 应直接命中内存缓存")
	}

	// 单台设备报错但池内仍有健康设备时（HasHealthyDevice=true），不应触发全局 30 秒冻结。
	c2 := newWithFetcher(&stubFetcher{
		fetchFn: func(ctx context.Context, bookID, itemID string) (string, string, error) {
			return "", "", &fqapi.SourceError{Reasons: []string{"单设备风控"}, RateLimited: true, HasHealthyDevice: true}
		},
	}, Options{Workers: 1, Delay: time.Millisecond})
	defer c2.Close()
	c2.Request("b1", web.ChapterMeta{ItemID: "x1"})
	_, _ = c2.WaitFor(context.Background(), "x1", time.Second)
	if c2.Paused() {
		t.Fatal("池内仍有未冷却的健康设备时不应一刀切冻结全局取章")
	}
}


