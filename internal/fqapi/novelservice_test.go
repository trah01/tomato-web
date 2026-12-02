package fqapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 正文服务返回：段间单换行，需要归一成空行分段。
func newNovelStub(t *testing.T, chapters map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/fqnovel/chapter/"):
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/fqnovel/chapter/"), "/")
			if len(parts) != 2 {
				http.NotFound(w, r)
				return
			}
			id := parts[1]
			text, ok := chapters[id]
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "message": "获取章节失败（可能触发风控）"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "success",
				"data": map[string]any{
					"chapterId":  id,
					"bookId":     parts[0],
					"title":      "第一章",
					"txtContent": text,
				},
			})
		case r.URL.Path == "/api/fq-signature/health":
			_, _ = w.Write([]byte(`{"status":"UP"}`))
		case r.URL.Path == "/api/device":
			var dev SignerDevice
			_ = json.NewDecoder(r.Body).Decode(&dev)
			if dev.DeviceID == "" {
				http.Error(w, "deviceId required", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestNovelServiceFetchChapter(t *testing.T) {
	srv := newNovelStub(t, map[string]string{"c1": "第一段\n第二段\n\n第三段"})
	defer srv.Close()

	ns := NewNovelService(srv.URL, 3*time.Second)
	res, err := ns.FetchChapter(context.Background(), "b1", "c1")
	if err != nil {
		t.Fatalf("FetchChapter: %v", err)
	}
	if res.Title != "第一章" || res.BookID != "b1" || res.ChapterID != "c1" {
		t.Fatalf("元信息不对: %+v", res)
	}
	if res.Content != "第一段\n\n第二段\n\n第三段" {
		t.Fatalf("段落归一不对: %q", res.Content)
	}
}

func TestNovelServiceBusinessError(t *testing.T) {
	srv := newNovelStub(t, nil)
	defer srv.Close()
	if _, err := NewNovelService(srv.URL, 3*time.Second).FetchChapter(context.Background(), "b1", "c1"); err == nil {
		t.Fatal("code != 0 应返回错误")
	}
}

func TestNovelServiceUpdateDevice(t *testing.T) {
	srv := newNovelStub(t, nil)
	defer srv.Close()
	err := NewNovelService(srv.URL, 3*time.Second).UpdateDevice(context.Background(), SignerDevice{DeviceID: "42", InstallID: "43"})
	if err != nil {
		t.Fatalf("UpdateDevice: %v", err)
	}
}

func TestChapterSourcePrefersNovelService(t *testing.T) {
	srv := newNovelStub(t, map[string]string{"c1": "只有正文服务能给出这章"})
	defer srv.Close()

	// Local 为 nil：只要正文服务可用，就不该碰纯算通道。
	cs := NewChapterSource(nil, nil)
	cs.SetNovel(NewNovelService(srv.URL, 3*time.Second))

	text, source, err := cs.Fetch(context.Background(), "b1", "c1")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if source != SourceNovelService {
		t.Fatalf("来源 = %s, 期望 %s", source, SourceNovelService)
	}
	if !strings.Contains(text, "只有正文服务") {
		t.Fatalf("正文不对: %q", text)
	}
}

func TestChapterSourceFetchBatchUsesNovelService(t *testing.T) {
	srv := newNovelStub(t, map[string]string{
		"c1": "第一章正文",
		"c2": "第二章正文",
	})
	defer srv.Close()

	cs := NewChapterSource(nil, nil)
	cs.SetNovel(NewNovelService(srv.URL, 3*time.Second))

	got, source, err := cs.FetchBatch(context.Background(), "b1", []string{"c1", "c2"})
	if err != nil {
		t.Fatalf("FetchBatch: %v", err)
	}
	if len(got) != 2 || got["c1"] == "" || got["c2"] == "" {
		t.Fatalf("批量结果不完整: %v", got)
	}
	if source != SourceNovelService {
		t.Fatalf("来源 = %s, 期望 %s", source, SourceNovelService)
	}
}

func TestChapterSourceNoSourceConfigured(t *testing.T) {
	cs := NewChapterSource(nil, nil)
	if _, _, err := cs.Fetch(context.Background(), "b1", "c1"); err == nil {
		t.Fatal("没有任何数据源时应报错")
	}
	if _, _, err := cs.FetchBatch(context.Background(), "b1", []string{"c1"}); err == nil {
		t.Fatal("没有任何数据源时批量应报错")
	}
}
