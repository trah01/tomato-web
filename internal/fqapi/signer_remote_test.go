package fqapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRemoteSignerSignURISendsURLAndHeaders(t *testing.T) {
	var got struct {
		URL       string            `json:"url"`
		HeaderMap map[string]string `json:"headerMap"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))
	defer srv.Close()

	rs := NewRemoteSigner(srv.URL, 3*time.Second)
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

func TestRemoteSignerFallsBackToPure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	remote := NewRemoteSigner(srv.URL, 2*time.Second)
	pure := NewPureSigner()
	chain := &FallbackSigner{Primary: remote, Fallback: pure}

	hdr := chain.SignBody(url.Values{"aid": {"1967"}, "device_id": {"42"}}, []byte(`{"a":1}`))
	if hdr == nil || hdr["x-argus"] == "" || hdr["x-khronos"] == "" {
		t.Fatalf("服务失败时应退回纯算签名，实际 %v", hdr)
	}
	if hdr["x-ss-stub"] == "" {
		t.Fatal("纯算签名应带 x-ss-stub")
	}
}

func TestRemoteSignerHealth(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"UP"}`))
	}))
	defer ok.Close()
	if err := NewRemoteSigner(ok.URL, 2*time.Second).Health(context.Background()); err != nil {
		t.Fatalf("健康检查应通过: %v", err)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer bad.Close()
	if err := NewRemoteSigner(bad.URL, 2*time.Second).Health(context.Background()); err == nil {
		t.Fatal("502 应判定为不可用")
	}
}
