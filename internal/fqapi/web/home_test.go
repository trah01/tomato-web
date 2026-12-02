package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestHomeCacheFastRetryAfterInitialFailure(t *testing.T) {
	var hits atomic.Int32
	hc := &http.Client{
		Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			if n == 1 {
				http.Error(w, "upstream down", http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"list":[{"bookId":"1","bookName":"测试书"}]}}`))
		})},
	}

	c := NewClient(hc)
	c.baseURL = "http://web.test"
	c.refreshInterval = time.Hour
	c.retryInitial = 20 * time.Millisecond
	c.retryMax = 100 * time.Millisecond
	defer c.Close()

	// 首次失败返回错误，但后台应按短退避快速重试，而不是锁死一小时。
	if _, err := c.FetchRecommend(context.Background()); err == nil {
		t.Fatal("首次失败应返回错误")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		list, err := c.FetchRecommend(context.Background())
		if err == nil && len(list) == 1 && list[0].BookName == "测试书" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("后台应在短退避内自动恢复，实际请求次数=%d", hits.Load())
}
