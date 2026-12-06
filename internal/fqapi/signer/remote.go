package signer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/local/fanqieweb/internal/resilience"
)

const (
	defaultBaseAPI = "https://api5-normal-sinfonlineb.fqnovel.com"
	defaultAppUA   = "com.dragon.read.oversea.gp/68132 (Linux; U; Android 12; zh_CN; ANA-AN00; Build/V417IR;tt-ok/3.12.13.4-tiktok)"
)

type statusError struct {
	Status int
	Body   string
	Msg    string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("signer: %s (status=%d body=%.200s)", e.Msg, e.Status, e.Body)
}

// RemoteSigner 调用本机 unidbg 签名服务生成完整签名头。
//
// 内置熔断器：服务连续失败后自动熔断并立即退回本地纯算（避免每次请求阻塞超时），
// 冷却结束后自动放行一次半开探测，服务恢复时无缝切回。
type RemoteSigner struct {
	BaseURL string
	Client  *http.Client
	breaker *resilience.CircuitBreaker
}

// NewRemoteSigner 创建带熔断保护的远程签名器。
func NewRemoteSigner(baseURL string, timeout time.Duration) *RemoteSigner {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &RemoteSigner{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: timeout},
		breaker: resilience.NewCircuitBreaker(resilience.BreakerConfig{
			Name:             "remote-signer",
			FailureThreshold: 2,
			Cooldown:         30 * time.Second,
			MaxCooldown:      5 * time.Minute,
		}),
	}
}

// Breaker 返回内部熔断器（供状态查询与测试使用）。
func (r *RemoteSigner) Breaker() *resilience.CircuitBreaker {
	return r.breaker
}

// Available 报告当前远程签名器是否处于可用状态（非熔断拒绝期）。
func (r *RemoteSigner) Available() bool {
	if r == nil || r.breaker == nil {
		return false
	}
	return !r.breaker.IsOpen()
}

// Sign 实现 Signer。
func (r *RemoteSigner) Sign(q url.Values, cookie string) map[string]string {
	return r.SignURIContext(context.Background(), defaultBaseAPI+"/reading/reader/full/v?"+q.Encode(), q, cookie, nil)
}

// SignBody 实现 BodySigner。
func (r *RemoteSigner) SignBody(q url.Values, body []byte) map[string]string {
	return r.SignURIContext(context.Background(), defaultBaseAPI+"/reading/reader/batch_full/v?"+q.Encode(), q, "", body)
}

// SignURI 实现 URISigner。
func (r *RemoteSigner) SignURI(target string, q url.Values, cookie string, body []byte) map[string]string {
	return r.SignURIContext(context.Background(), target, q, cookie, body)
}

// SignURIContext 按完整请求 URL 签名，尊重调用方 context 并受熔断器保护。
//
// 熔断或失败时返回 nil，由 FallbackSigner 立即退回纯算。
func (r *RemoteSigner) SignURIContext(ctx context.Context, target string, _ url.Values, cookie string, body []byte) map[string]string {
	return r.SignRequest(ctx, target, map[string]string{
		"cookie":     cookie,
		"user-agent": defaultAppUA,
		"accept":     "application/json; charset=utf-8,application/x-protobuf",
	}, body)
}

// SignRequest 按实际将发出的 HTTP 请求头调用远程 unidbg 生成签名，确保签发头与电文一致。
func (r *RemoteSigner) SignRequest(ctx context.Context, target string, headers map[string]string, body []byte) map[string]string {
	if r == nil || r.BaseURL == "" {
		return nil
	}
	if r.breaker != nil && !r.breaker.Allow() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, r.Client.Timeout)
	defer cancel()

	headerMap := map[string]string{
		"cookie":     "",
		"user-agent": defaultAppUA,
		"accept":     "application/json; charset=utf-8,application/x-protobuf",
	}
	for k, v := range headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" || lk == "accept-encoding" {
			continue
		}
		if v != "" || lk == "cookie" {
			headerMap[lk] = v
		}
	}
	if len(body) > 0 {
		if headerMap["x-ss-stub"] == "" {
			headerMap["x-ss-stub"] = strings.ToUpper(MD5HexBytes(body))
		}
		if headerMap["content-type"] == "" {
			headerMap["content-type"] = "application/json; charset=utf-8"
		}
	}

	sig, err := r.signWithMap(reqCtx, target, headerMap)
	if err != nil && shouldFallbackLegacyEndpoint(err) {
		// 仅在接口不存在/不支持时回退老版本字符串接口，避免网络超时时重复阻塞。
		hdrStr := "cookie\r\n" + headerMap["cookie"] + "\r\nuser-agent\r\n" + headerMap["user-agent"] +
			"\r\naccept\r\n" + headerMap["accept"]
		if s, ok := headerMap["x-ss-stub"]; ok && s != "" {
			hdrStr += "\r\nx-ss-stub\r\n" + s
		}
		sig, err = r.signWithString(reqCtx, target, hdrStr)
	}

	if err != nil || len(sig) == 0 {
		if r.breaker != nil && ctx.Err() == nil {
			reason := "空签名"
			if err != nil {
				reason = err.Error()
			}
			r.breaker.RecordFailure(reason)
		}
		return nil
	}
	if stub := headerMap["x-ss-stub"]; stub != "" && sig["x-ss-stub"] == "" {
		sig["x-ss-stub"] = stub
	}
	if r.breaker != nil {
		r.breaker.RecordSuccess()
	}
	return sig
}

func shouldFallbackLegacyEndpoint(err error) bool {
	var se *statusError
	if !errors.As(err, &se) {
		return false
	}
	return se.Status == http.StatusNotFound ||
		se.Status == http.StatusMethodNotAllowed ||
		se.Status == http.StatusNotImplemented
}

func (r *RemoteSigner) signWithMap(ctx context.Context, targetURL string, headerMap map[string]string) (map[string]string, error) {
	payload := map[string]any{"url": targetURL, "headerMap": headerMap}
	raw, err := r.postJSON(ctx, "/api/fq-signature/generateSignatureWithMap", payload)
	if err != nil {
		return nil, err
	}
	return normalizeSigHeaders(raw)
}

func (r *RemoteSigner) signWithString(ctx context.Context, targetURL, headerStr string) (map[string]string, error) {
	payload := map[string]any{"url": targetURL, "headers": headerStr}
	raw, err := r.postJSON(ctx, "/api/fq-signature/generateSignature", payload)
	if err != nil {
		return nil, err
	}
	return normalizeSigHeaders(raw)
}

func (r *RemoteSigner) postJSON(ctx context.Context, path string, payload any) (map[string]string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("签名服务不可达: %w", err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)

	if resp.StatusCode >= 400 {
		return nil, &statusError{Status: resp.StatusCode, Body: string(rawResp), Msg: "签名服务返回错误"}
	}
	var out map[string]string
	if err := json.Unmarshal(rawResp, &out); err != nil {
		return nil, &statusError{Status: resp.StatusCode, Body: string(rawResp), Msg: "签名服务响应非 JSON"}
	}
	return out, nil
}

func normalizeSigHeaders(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for k, v := range in {
		lk := strings.ToLower(k)
		if lk == "x-soter" || lk == "x-neptune" || v == "" {
			continue
		}
		out[lk] = v
	}
	if _, ok := out["x-argus"]; !ok {
		if _, ok := out["x-gorgon"]; !ok {
			return nil, fmt.Errorf("签名服务未返回 x-argus / x-gorgon")
		}
	}
	return out, nil
}

// Health 检查签名服务是否可用，并同步更新熔断器状态。
func (r *RemoteSigner) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.BaseURL+"/api/fq-signature/health", nil)
	if err != nil {
		return err
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("签名服务健康检查失败: HTTP %d", resp.StatusCode)
	}
	if !strings.Contains(string(raw), "UP") && !strings.Contains(string(raw), `"ok"`) {
		return fmt.Errorf("签名服务健康检查返回异常: %.120s", raw)
	}
	if r.breaker != nil {
		r.breaker.RecordSuccess()
	}
	return nil
}
