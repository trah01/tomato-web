package account

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestNormalizeTimestampSec(t *testing.T) {
	cases := []struct {
		name string
		in   int64
		want int64
	}{
		{"zero", 0, 0},
		{"negative", -50, 0},
		{"unix_seconds", 1765176242, 1765176242},
		{"unix_milliseconds", 1765176242850, 1765176242},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeTimestampSec(tc.in); got != tc.want {
				t.Fatalf("NormalizeTimestampSec(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestDiffBookProgress(t *testing.T) {
	t.Run("phone cloud newer than computer local picks cloud", func(t *testing.T) {
		cloud := Progress{BookID: "1001", ItemID: "ch25", ReadTimestamp: 1765180000}
		local := LocalRecord{BookID: "1001", ItemID: "ch10", Index: 9, ReadTimestamp: 1765170000000}
		got := DiffBookProgress(cloud, local)
		if got.Winner != "cloud" || got.ItemID != "ch25" || got.NeedUpload {
			t.Fatalf("unexpected diff: %+v", got)
		}
		if got.ReadTimestamp != 1765180000 {
			t.Fatalf("ReadTimestamp=%d, want 1765180000", got.ReadTimestamp)
		}
	})

	t.Run("computer local newer than phone cloud picks local and marks upload", func(t *testing.T) {
		cloud := Progress{BookID: "1001", ItemID: "ch10", ReadTimestamp: 1765170000}
		local := LocalRecord{BookID: "1001", ItemID: "ch30", Index: 29, ReadTimestamp: 1765185000000}
		got := DiffBookProgress(cloud, local)
		if got.Winner != "local" || got.ItemID != "ch30" || got.Index != 29 || !got.NeedUpload {
			t.Fatalf("unexpected diff: %+v", got)
		}
		if got.ReadTimestamp != 1765185000 {
			t.Fatalf("ReadTimestamp=%d, want 1765185000", got.ReadTimestamp)
		}
	})

	t.Run("three-way baseline resolves clock skew when local unchanged since sync", func(t *testing.T) {
		// 电脑时钟快了 10 分钟（local 时间戳更大），但 local 仍停留在上次同步的 ch10，手机已读到 ch12
		cloud := Progress{BookID: "1001", ItemID: "ch12", ReadTimestamp: 1765170100}
		local := LocalRecord{
			BookID:        "1001",
			ItemID:        "ch10",
			Index:         9,
			ReadTimestamp: 1765170600,
			SyncedItemID:  "ch10",
		}
		got := DiffBookProgress(cloud, local)
		if got.Winner != "cloud" || got.ItemID != "ch12" || got.NeedUpload {
			t.Fatalf("expected cloud to win via 3-way baseline despite clock skew, got %+v", got)
		}
	})

	t.Run("three-way baseline resolves clock skew when cloud unchanged since sync", func(t *testing.T) {
		// 手机时钟快了 10 分钟，但云端仍停留在上次同步的 ch10，电脑已继续读到 ch15
		cloud := Progress{BookID: "1001", ItemID: "ch10", ReadTimestamp: 1765170600}
		local := LocalRecord{
			BookID:        "1001",
			ItemID:        "ch15",
			Index:         14,
			ReadTimestamp: 1765170100,
			SyncedItemID:  "ch10",
		}
		got := DiffBookProgress(cloud, local)
		if got.Winner != "local" || got.ItemID != "ch15" || !got.NeedUpload {
			t.Fatalf("expected local to win via 3-way baseline, got %+v", got)
		}
	})

	t.Run("same chapter marks same without redundant upload", func(t *testing.T) {
		cloud := Progress{BookID: "1001", ItemID: "ch20", ReadTimestamp: 1765170000}
		local := LocalRecord{BookID: "1001", ItemID: "ch20", Index: 19, ReadTimestamp: 1765170005}
		got := DiffBookProgress(cloud, local)
		if got.Winner != "same" || got.ItemID != "ch20" || got.NeedUpload {
			t.Fatalf("unexpected diff: %+v", got)
		}
		if got.ReadTimestamp != 1765170005 {
			t.Fatalf("ReadTimestamp=%d, want max timestamp 1765170005", got.ReadTimestamp)
		}
	})

	t.Run("handles missing or zero item ids cleanly", func(t *testing.T) {
		onlyCloud := DiffBookProgress(Progress{BookID: "1", ItemID: "ch2", ReadTimestamp: 100}, LocalRecord{BookID: "1", ItemID: "0"})
		if onlyCloud.Winner != "cloud" || onlyCloud.ItemID != "ch2" {
			t.Fatalf("onlyCloud=%+v", onlyCloud)
		}
		onlyLocal := DiffBookProgress(Progress{BookID: "1", ItemID: "0"}, LocalRecord{BookID: "1", ItemID: "ch3", Index: 2, ReadTimestamp: 200})
		if onlyLocal.Winner != "local" || onlyLocal.ItemID != "ch3" || !onlyLocal.NeedUpload {
			t.Fatalf("onlyLocal=%+v", onlyLocal)
		}
		neither := DiffBookProgress(Progress{BookID: "1"}, LocalRecord{BookID: "1"})
		if neither.Winner != "none" {
			t.Fatalf("neither=%+v", neither)
		}
		zeroCloudTs := DiffBookProgress(Progress{BookID: "1", ItemID: "ch2", ReadTimestamp: 0}, LocalRecord{BookID: "1", ItemID: "ch4", Index: 3, ReadTimestamp: 150})
		if zeroCloudTs.Winner != "local" || !zeroCloudTs.NeedUpload {
			t.Fatalf("zeroCloudTs=%+v", zeroCloudTs)
		}
		zeroBothTs := DiffBookProgress(Progress{BookID: "1", ItemID: "ch5", ReadTimestamp: 0}, LocalRecord{BookID: "1", ItemID: "ch4", ReadTimestamp: 0})
		if zeroBothTs.Winner != "cloud" || zeroBothTs.ItemID != "ch5" {
			t.Fatalf("zeroBothTs=%+v", zeroBothTs)
		}
	})
}

func TestReadProgressDeduplicatesAndNormalizesCloudRecords(t *testing.T) {
	var mu sync.Mutex
	var uploaded []map[string]any

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case progressPath:
			// 模拟云端返回同一本书的多条记录（前新后旧，且混有毫秒与秒时间戳）
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"book_id": "b1", "item_id": "ch_new", "read_timestamp": 1765180000000},
					{"book_id": "b1", "item_id": "ch_old", "read_timestamp": 1765170000},
					{"book_id": "b2", "item_id": "ch_b2_old", "read_timestamp": 1765160000},
					{"book_id": "b2", "item_id": "ch_b2_new", "read_timestamp": 1765190000},
				},
			})
		case "/api/bookshelf/multidetail":
			var req struct {
				Books []struct {
					BookID string `json:"book_id"`
					ItemID string `json:"item_id"`
				} `json:"books"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			details := make([]map[string]any, 0, len(req.Books))
			for _, b := range req.Books {
				if b.BookID == "b3" {
					// 模拟 multidetail 未返回书名，回退到 simple/info 补全
					continue
				}
				details = append(details, map[string]any{
					"book_id":         b.BookID,
					"book_name":       "书名-" + b.BookID,
					"author_name":     "作者-" + b.BookID,
					"item_id":         b.ItemID,
					"item_show_title": "标题-" + b.ItemID,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"detail_list": details},
			})
		case updateProgPath:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			uploaded = append(uploaded, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case shelfInfoPath:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"book_shelf_info": []map[string]any{
						{"book_id": "b1"},
						{"book_id": "b_unread"},
					},
				},
			})
		case "/api/book/simple/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"bookList": []map[string]any{
						{"book_id": "b1", "book_name": "书名-b1", "author_name": "作者-b1"},
						{"book_id": "b3", "book_name": "书名-b3", "author_name": "作者-b3"},
						{"book_id": "b_unread", "book_name": "未读书籍", "author_name": "作者-未读"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})

	acct := New("")
	acct.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result(), nil
	})
	acct.user = &UserInfo{ID: "42", Name: "tester"}

	ctx := context.Background()
	list, err := acct.ReadProgress(ctx)
	if err != nil {
		t.Fatalf("ReadProgress error: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(list)=%d, want 2", len(list))
	}
	if list[0].BookID != "b2" || list[0].ItemID != "ch_b2_new" || list[0].ReadTimestamp != 1765190000 {
		t.Fatalf("list[0]=%+v, want b2/ch_b2_new@1765190000", list[0])
	}
	if list[1].BookID != "b1" || list[1].ItemID != "ch_new" || list[1].ReadTimestamp != 1765180000 {
		t.Fatalf("list[1]=%+v, want b1/ch_new@1765180000 (should not be overwritten by older duplicate)", list[1])
	}

	// 验证 ReadHistoryWithLocal：b1 云端更新(1765180000 > 1765175000)，b2 本地更新(1765195000 > 1765190000)，b3 仅本地存在
	books, decisions, err := acct.ReadHistoryWithLocal(ctx, []LocalRecord{
		{BookID: "b1", ItemID: "ch_pc_stale", Index: 3, ReadTimestamp: 1765175000000},
		{BookID: "b2", ItemID: "ch_pc_older_dup", Index: 50, ReadTimestamp: 1765191000000},
		{BookID: "b2", ItemID: "ch_pc_latest", Index: 55, ReadTimestamp: 1765195000000},
		{BookID: "b2", ItemID: "ch_pc_older_after", Index: 51, ReadTimestamp: 1765192000000},
		{BookID: "b3", ItemID: "ch_pc_only", Index: -1, ReadTimestamp: 1765185000000},
	})
	if err != nil {
		t.Fatalf("ReadHistoryWithLocal error: %v", err)
	}
	if len(books) != 3 || len(decisions) != 3 {
		t.Fatalf("books=%d decisions=%d, want 3", len(books), len(decisions))
	}
	if books[0].BookID != "b2" || books[0].LastReadItem != "ch_pc_latest" || books[0].ChapterTitle != "标题-ch_pc_latest" {
		t.Fatalf("books[0]=%+v, want b2 with latest local chapter", books[0])
	}
	if books[1].BookID != "b3" || books[1].LastReadItem != "ch_pc_only" {
		t.Fatalf("books[1]=%+v, want b3 local-only book", books[1])
	}
	if books[2].BookID != "b1" || books[2].LastReadItem != "ch_new" {
		t.Fatalf("books[2]=%+v, want b1 with newer cloud chapter", books[2])
	}

	mu.Lock()
	upCount := len(uploaded)
	mu.Unlock()
	if upCount != 2 {
		t.Fatalf("expected 2 newer local records uploaded to cloud, got %d", upCount)
	}

	// 验证 VShelfWithLocal：未读书籍不会被 multidetail 污染为 "0" 章节标题
	shelfBooks, _, err := acct.VShelfWithLocal(ctx, []LocalRecord{
		{BookID: "b1", ItemID: "ch_pc_shelf_newer", Index: 88, ReadTimestamp: 1765199000},
	})
	if err != nil {
		t.Fatalf("VShelfWithLocal error: %v", err)
	}
	if len(shelfBooks) != 2 {
		t.Fatalf("len(shelfBooks)=%d, want 2", len(shelfBooks))
	}
	if shelfBooks[0].LastReadItem != "ch_pc_shelf_newer" || shelfBooks[0].ChapterTitle != "标题-ch_pc_shelf_newer" {
		t.Fatalf("shelfBooks[0]=%+v", shelfBooks[0])
	}
	if shelfBooks[1].BookID != "b_unread" || shelfBooks[1].LastReadItem != "" || shelfBooks[1].ChapterTitle != "" {
		t.Fatalf("unread shelf book should stay unread, got %+v", shelfBooks[1])
	}

	// 验证无本地记录时的默认包装方法与异常边界
	if plainHist, err := acct.ReadHistory(ctx); err != nil || len(plainHist) != 2 {
		t.Fatalf("ReadHistory len=%d err=%v", len(plainHist), err)
	}
	if plainShelf, err := acct.VShelf(ctx); err != nil || len(plainShelf) != 2 {
		t.Fatalf("VShelf len=%d err=%v", len(plainShelf), err)
	}
	if err := acct.UpdateProgress(ctx, "", "ch1", 0); err == nil {
		t.Fatalf("expected error on empty bookId")
	}
	if err := acct.UpdateProgress(ctx, "b1", "ch99", 5); err != nil {
		t.Fatalf("UpdateProgress unexpected error: %v", err)
	}
}
