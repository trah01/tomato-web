package fqapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RemoteSigner 调用本机 unidbg 签名服务生成完整签名头。
//
// 本地纯算（PureSigner）只覆盖 x-argus / x-ladon / x-khronos / x-ss-stub，
// 缺 x-helios / x-medusa 这类由 libmetasec_ml.so 产出的头，命中风控的概率更高。
// unidbg 服务（signer-java）直接模拟 so 执行，签名齐全，作为纯算之外的备选通道。
//
// 服务需实现两个接口之一（两者都支持时优先 Map 形式）：
//
//	POST /api/fq-signature/generateSignatureWithMap
//	  {"url": "https://host/path?query", "headerMap": {"cookie": "...", "user-agent": "..."}}
//	  -> {"X-Gorgon": "...", "X-Argus": "...", ...}
//
//	POST /api/fq-signature/generateSignature
//	  {"url": "...", "headers": "k\r\nv\r\nk\r\nv"}
//
// 拿不到签名时返回 nil，由 FallbackSigner 退回本地纯算。
type RemoteSigner struct {
	BaseURL string
	Client  *http.Client
}

// NewRemoteSigner 创建远程签名器。
func NewRemoteSigner(baseURL string, timeout time.Duration) *RemoteSigner {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &RemoteSigner{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: timeout},
	}
}

// Sign 实现 Signer：只有查询串，没有请求体。
func (r *RemoteSigner) Sign(q url.Values, cookie string) map[string]string {
	return r.SignURI(baseAPI+"/reading/reader/full/v?"+q.Encode(), q, cookie, nil)
}

// SignBody 实现 BodySigner：请求体的 MD5 作为 x-ss-stub 一起送签。
func (r *RemoteSigner) SignBody(q url.Values, body []byte) map[string]string {
	return r.SignURI(baseAPI+"/reading/reader/batch_full/v?"+q.Encode(), q, "", body)
}

// SignURI 按完整请求 URL 签名（服务端需要 host/path/query 全量信息）。
//
// 失败返回 nil；调用方（FallbackSigner）据此回退纯算。
func (r *RemoteSigner) SignURI(target string, q url.Values, cookie string, body []byte) map[string]string {
	ctx, cancel := context.WithTimeout(context.Background(), r.Client.Timeout)
	defer cancel()

	headerMap := map[string]string{
		"cookie":     cookie,
		"user-agent": userAgentApp,
		"accept":     "application/json; charset=utf-8,application/x-protobuf",
	}
	if len(body) > 0 {
		headerMap["x-ss-stub"] = strings.ToUpper(md5hex(string(body)))
		headerMap["content-type"] = "application/json; charset=utf-8"
	}

	sig, err := r.signWithMap(ctx, target, headerMap)
	if err != nil {
		// 老版本服务只实现了字符串格式接口。
		hdrStr := "cookie\r\n" + cookie + "\r\nuser-agent\r\n" + userAgentApp +
			"\r\naccept\r\napplication/json; charset=utf-8,application/x-protobuf"
		if s, ok := headerMap["x-ss-stub"]; ok {
			hdrStr += "\r\nx-ss-stub\r\n" + s
		}
		sig, err = r.signWithString(ctx, target, hdrStr)
		if err != nil {
			return nil
		}
	}
	if len(sig) == 0 {
		return nil
	}
	return sig
}

// signWithMap 调用 generateSignatureWithMap。
func (r *RemoteSigner) signWithMap(ctx context.Context, targetURL string, headerMap map[string]string) (map[string]string, error) {
	payload := map[string]any{"url": targetURL, "headerMap": headerMap}
	raw, err := r.postJSON(ctx, "/api/fq-signature/generateSignatureWithMap", payload)
	if err != nil {
		return nil, err
	}
	return normalizeSigHeaders(raw)
}

// signWithString 调用 generateSignature（\r\n 分隔字符串格式）。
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

	var out map[string]string
	if err := json.Unmarshal(rawResp, &out); err != nil {
		return nil, &APIError{Status: resp.StatusCode, Body: string(rawResp), Msg: "签名服务响应非 JSON"}
	}
	if resp.StatusCode >= 400 {
		return nil, &APIError{Status: resp.StatusCode, Body: string(rawResp), Msg: "签名服务返回错误"}
	}
	return out, nil
}

// normalizeSigHeaders 把服务返回的头名统一成小写 HTTP 名（unidbg 返回 X-Gorgon）。
func normalizeSigHeaders(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for k, v := range in {
		lk := strings.ToLower(k)
		// X-Soter / X-Neptune 不是请求头，直接丢掉。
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

// Health 检查签名服务是否可用。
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
	return nil
}

// FallbackSigner 串联两种签名器：优先用 Primary（远程 unidbg），
// Primary 不可用或没给出签名时退回 Fallback（本地纯算）。
//
// 两者都实现 Signer / BodySigner / URISigner，调用方无需关心当前走哪条路。
type FallbackSigner struct {
	Primary  Signer
	Fallback Signer
}

// Sign 实现 Signer。
func (f *FallbackSigner) Sign(q url.Values, cookie string) map[string]string {
	if f.Primary != nil {
		if h := f.Primary.Sign(q, cookie); len(h) > 0 {
			return h
		}
	}
	return f.Fallback.Sign(q, cookie)
}

// SignBody 实现 BodySigner。
func (f *FallbackSigner) SignBody(q url.Values, body []byte) map[string]string {
	if f.Primary != nil {
		if bs, ok := f.Primary.(BodySigner); ok {
			if h := bs.SignBody(q, body); len(h) > 0 {
				return h
			}
		}
	}
	if bs, ok := f.Fallback.(BodySigner); ok {
		return bs.SignBody(q, body)
	}
	return f.Fallback.Sign(q, "")
}

// SignURI 实现 URISigner：远程签名器需要完整 URL，纯算忽略该参数。
func (f *FallbackSigner) SignURI(target string, q url.Values, cookie string, body []byte) map[string]string {
	if f.Primary != nil {
		if us, ok := f.Primary.(URISigner); ok {
			if h := us.SignURI(target, q, cookie, body); len(h) > 0 {
				return h
			}
		}
	}
	if us, ok := f.Fallback.(URISigner); ok {
		return us.SignURI(target, q, cookie, body)
	}
	if bs, ok := f.Fallback.(BodySigner); ok && len(body) > 0 {
		return bs.SignBody(q, body)
	}
	return f.Fallback.Sign(q, cookie)
}
