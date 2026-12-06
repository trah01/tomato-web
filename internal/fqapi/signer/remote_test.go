package signer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/local/fanqieweb/internal/resilience"
)

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func newTestRemote(h http.HandlerFunc) *RemoteSigner {
	rs := NewRemoteSigner("http://signer.test", 2*time.Second)
	rs.Client = &http.Client{Timeout: 2 * time.Second, Transport: handlerTransport{h: h}}
	return rs
}

func TestRemoteSignerSignURISendsURLAndHeaders(t *testing.T) {
	var got struct {
		URL       string            `json:"url"`
		HeaderMap map[string]string `json:"headerMap"`
	}
	rs := newTestRemote(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/fq-signature/generateSignatureWithMap" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"X-Argus":   "argus-value",
			"X-Gorgon":  "8404abcd",
			"X-Heilos":  "helios-value",
			"X-Soter":   "should-be-dropped",
			"X-Khronos": "1700000000",
		})
	})

	q := url.Values{"aid": {"1967"}, "device_id": {"42"}}
	hdr := rs.SignURI("https://api5-normal-sinfonlineb.fqnovel.com/reading/reader/full/v?aid=1967", q, "install_id=1", []byte(`{"x":1}`))
	if hdr == nil {
		t.Fatal("签名结果为空")
	}
	if hdr["x-argus"] != "argus-value" || hdr["x-gorgon"] != "8404abcd" {
		t.Fatalf("签名头未正确转小写: %v", hdr)
	}
	if _, ok := hdr["x-soter"]; ok {
		t.Fatal("X-Soter 不该出现在请求头里")
	}
	if !strings.Contains(got.URL, "/reading/reader/full/v") {
		t.Fatalf("送签 URL 不对: %s", got.URL)
	}
	if got.HeaderMap["cookie"] != "install_id=1" {
		t.Fatalf("cookie 没送给签名服务: %v", got.HeaderMap)
	}
	if got.HeaderMap["x-ss-stub"] == "" {
		t.Fatal("有请求体时应带 x-ss-stub")
	}
}

func TestRemoteSignerLegacyFallbackOnlyOnNotFound(t *testing.T) {
	var mapHits, legacyHits atomic.Int32
	rs := newTestRemote(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fq-signature/generateSignatureWithMap":
			mapHits.Add(1)
			http.NotFound(w, r)
		case "/api/fq-signature/generateSignature":
			legacyHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"X-Argus": "legacy-argus"})
		}
	})

	hdr := rs.SignURI("https://example.com/test", url.Values{"aid": {"1967"}}, "", nil)
	if hdr["x-argus"] != "legacy-argus" {
		t.Fatalf("404 时应回退旧接口, 实际 %v", hdr)
	}
	if mapHits.Load() != 1 || legacyHits.Load() != 1 {
		t.Fatalf("命中次数异常: map=%d legacy=%d", mapHits.Load(), legacyHits.Load())
	}
}

func TestRemoteSignerCircuitBreakerOpensAndRecovers(t *testing.T) {
	var healthy atomic.Bool
	var hits atomic.Int32

	rs := newTestRemote(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !healthy.Load() {
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"X-Argus": "recovered-argus"})
	})

	now := time.Unix(1700000000, 0)
	rs.breaker = resilience.NewCircuitBreaker(resilience.BreakerConfig{
		Name:             "remote-signer",
		FailureThreshold: 2,
		Cooldown:         30 * time.Second,
		Now:              func() time.Time { return now },
	})
	chain := &FallbackSigner{Primary: rs, Fallback: NewPureSigner()}

	q := url.Values{"aid": {"1967"}, "device_id": {"42"}}
	for i := 0; i < 2; i++ {
		hdr := chain.SignBody(q, []byte(`{"a":1}`))
		if hdr["x-argus"] == "" || hdr["x-ss-stub"] == "" {
			t.Fatalf("第 %d 次应退回纯算签名, 实际 %v", i+1, hdr)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("500 时不应再打 legacy 接口: hits=%d", hits.Load())
	}
	if chain.PrimaryAvailable() {
		t.Fatal("连续失败达到阈值后应进入熔断状态")
	}

	// 熔断期间直接退回纯算，不再请求远程服务。
	_ = chain.SignBody(q, []byte(`{"a":1}`))
	if hits.Load() != 2 {
		t.Fatalf("熔断期间不应请求远程服务: hits=%d", hits.Load())
	}

	// 冷却结束后服务恢复，半开探测成功自动切回远程签名。
	healthy.Store(true)
	now = now.Add(30 * time.Second)
	hdr := chain.SignURI("https://example.com/a", q, "", nil)
	if hdr["x-argus"] != "recovered-argus" {
		t.Fatalf("冷却后应自动探测恢复远程签名, 实际 %v", hdr)
	}
	if !chain.PrimaryAvailable() {
		t.Fatal("恢复后主签名器应标记为可用")
	}
}

func TestRemoteSignerHealth(t *testing.T) {
	ok := newTestRemote(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"UP"}`))
	})
	if err := ok.Health(context.Background()); err != nil {
		t.Fatalf("健康检查应通过: %v", err)
	}

	bad := newTestRemote(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	})
	if err := bad.Health(context.Background()); err == nil {
		t.Fatal("502 应判定为不可用")
	}
}

func TestPureSignerDynamicAIDAndGorgon(t *testing.T) {
	ps := NewPureSigner()
	h := ps.SignRawQuery("aid=3040&device_id=123456&iid=654321&version_name=6.5.1.32", []byte(`{"a":1}`), false)
	if h["x-argus"] == "" || h["x-ladon"] == "" || h["x-ss-stub"] == "" {
		t.Fatalf("缺少基础签名头: %v", h)
	}
	if !strings.HasPrefix(h["x-gorgon"], "8404") || len(h["x-gorgon"]) != 44 {
		t.Fatalf("默认请求也应附带合法 x-gorgon: %q", h["x-gorgon"])
	}
	hNoIID := ps.SignRawQuery("aid=3040&device_id=123456&version_name=6.5.1.32", nil, false)
	hWithIID := ps.SignRawQuery("aid=3040&device_id=123456&iid=7400000000000000002&version_name=6.5.1.32", nil, false)
	if len(hWithIID["x-argus"]) <= len(hNoIID["x-argus"]) {
		t.Fatalf("x-argus 应写入 iid(field 16)，实际长度未增长: with=%d without=%d", len(hWithIID["x-argus"]), len(hNoIID["x-argus"]))
	}
	if ps.aidFromQuery("q=test&aid=13&offset=0") != 13 {
		t.Fatalf("应动态解析 aid=13")
	}
}

func TestRemoteSignerSignRequestPreservesCallerHeaders(t *testing.T) {
	var got struct {
		HeaderMap map[string]string `json:"headerMap"`
	}
	rs := newTestRemote(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]string{"X-Argus": "ok-argus"})
	})
	wantUA := "com.dragon.read/65132 (Linux; U; Android 12; zh_CN; MI 12; Build/V417IR;tt-ok/3.12.13.4-tiktok)"
	hdr := SignRequestWithHeaders(context.Background(), rs, "https://example.com/a?aid=1967", nil, map[string]string{
		"User-Agent": wantUA,
		"Cookie":     "store-region=cn-zj; install_id=9002",
	}, nil)
	if hdr["x-argus"] != "ok-argus" {
		t.Fatalf("签名失败: %v", hdr)
	}
	if got.HeaderMap["user-agent"] != wantUA || got.HeaderMap["cookie"] != "store-region=cn-zj; install_id=9002" {
		t.Fatalf("远程签名应透传真实请求头而非硬编码覆盖: %v", got.HeaderMap)
	}
}


