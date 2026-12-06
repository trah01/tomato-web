package fqapi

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
	"sync/atomic"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/resilience"
)

// ErrCircuitOpen 表示某条通道当前处于熔断状态，调用方应直接切换到下一保底通道。
var ErrCircuitOpen = errors.New("通道已熔断，跳过")

var errBatchEndpointUnsupported = errors.New("正文服务不支持批量端点")

// NovelService 是本机 unidbg 签名/正文服务（signer-java）的客户端。
//
// 内置熔断器：服务不可达、5xx 或换设备后仍持续命中风控时立即熔断，
// 让 ChapterSource 0ms 切回本地批量保底，冷却结束后自动半开探测恢复。
type NovelService struct {
	BaseURL          string
	Client           *http.Client
	breaker          *resilience.CircuitBreaker
	batchUnsupported atomic.Bool
}

// NewNovelService 创建带熔断保护的正文服务客户端。
func NewNovelService(baseURL string, timeout time.Duration) *NovelService {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &NovelService{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: timeout},
		breaker: resilience.NewCircuitBreaker(resilience.BreakerConfig{
			Name:             "novel-service",
			FailureThreshold: 2,
			Cooldown:         30 * time.Second,
			MaxCooldown:      5 * time.Minute,
		}),
	}
}

// Breaker 返回内部熔断器。
func (n *NovelService) Breaker() *resilience.CircuitBreaker {
	return n.breaker
}

// Available 报告正文服务当前是否未熔断。
func (n *NovelService) Available() bool {
	if n == nil || n.breaker == nil {
		return false
	}
	return !n.breaker.IsOpen()
}

// ChapterResult 是一章的取数结果。
type ChapterResult struct {
	ChapterID string `json:"chapterId"`
	BookID    string `json:"bookId"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	WordCount int    `json:"wordCount"`
}

type chapterDataPayload struct {
	ChapterID  string `json:"chapterId"`
	BookID     string `json:"bookId"`
	Title      string `json:"title"`
	RawContent string `json:"rawContent"`
	TxtContent string `json:"txtContent"`
	Content    string `json:"content"`
	WordCount  int    `json:"wordCount"`
}

type chapterEnvelope struct {
	Code    int                `json:"code"`
	Message string             `json:"message"`
	Data    chapterDataPayload `json:"data"`
}

type batchChapterEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Chapters map[string]chapterDataPayload `json:"chapters"`
	} `json:"data"`
}

func normalizeParagraphs(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.Trim(ln, " \t\u00a0\u3000")
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n\n")
}

func extractPayloadText(d chapterDataPayload) string {
	content := firstNonEmpty(d.TxtContent, d.Content)
	if strings.TrimSpace(content) == "" {
		return CleanContent(d.RawContent)
	}
	return normalizeParagraphs(content)
}

func (n *NovelService) doRequest(ctx context.Context, method, target string, body []byte) ([]byte, int, error) {
	var r io.Reader
	if len(body) > 0 {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, r)
	if err != nil {
		return nil, 0, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		if n.breaker != nil && ctx.Err() == nil {
			n.breaker.RecordFailure(err.Error())
		}
		return nil, 0, fmt.Errorf("正文服务不可达: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, nil
}

// FetchChapter 取单章正文（已解密、已去混淆），受熔断器保护。
func (n *NovelService) FetchChapter(ctx context.Context, bookID, chapterID string) (*ChapterResult, error) {
	if n.breaker != nil && !n.breaker.Allow() {
		return nil, fmt.Errorf("正文服务%w", ErrCircuitOpen)
	}
	u := fmt.Sprintf("%s/api/fqnovel/chapter/%s/%s", n.BaseURL, url.PathEscape(bookID), url.PathEscape(chapterID))
	raw, status, err := n.doRequest(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		apiErr := &APIError{Status: status, Body: string(raw), Msg: "正文服务返回错误"}
		if n.breaker != nil && status >= 500 {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	var env chapterEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		apiErr := &APIError{Status: status, Body: string(raw), Msg: "正文服务响应非 JSON"}
		if n.breaker != nil {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	if env.Code != 0 {
		apiErr := &APIError{Status: status, Code: env.Code, Body: string(raw), Msg: "正文服务业务错误: " + env.Message}
		if n.breaker != nil && !ShouldRotateDevice(apiErr) {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	content := extractPayloadText(env.Data)
	if strings.TrimSpace(content) == "" {
		return nil, &APIError{Status: status, Body: "", Msg: "正文服务返回空正文"}
	}
	if n.breaker != nil {
		n.breaker.RecordSuccess()
	}
	return &ChapterResult{
		ChapterID: firstNonEmpty(env.Data.ChapterID, chapterID),
		BookID:    firstNonEmpty(env.Data.BookID, bookID),
		Title:     env.Data.Title,
		Content:   content,
		WordCount: env.Data.WordCount,
	}, nil
}

// FetchBatch 单次请求拉取多章正文（调用 /api/fqnovel/chapter/batch，杜绝逐章高频请求触发 ILLEGAL_ACCESS）。
func (n *NovelService) FetchBatch(ctx context.Context, bookID string, chapterIDs []string) (map[string]string, error) {
	if len(chapterIDs) == 0 {
		return map[string]string{}, nil
	}
	if n.breaker != nil && !n.breaker.Allow() {
		return nil, fmt.Errorf("正文服务%w", ErrCircuitOpen)
	}
	payload, err := json.Marshal(map[string]any{"bookId": bookID, "chapterIds": chapterIDs})
	if err != nil {
		return nil, err
	}
	raw, status, err := n.doRequest(ctx, http.MethodPost, n.BaseURL+"/api/fqnovel/chapter/batch", payload)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented {
		n.batchUnsupported.Store(true)
		return nil, errBatchEndpointUnsupported
	}
	if status >= 400 {
		apiErr := &APIError{Status: status, Body: string(raw), Msg: "正文服务批量接口错误"}
		if n.breaker != nil && status >= 500 {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	var env batchChapterEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		apiErr := &APIError{Status: status, Body: string(raw), Msg: "正文服务批量响应非 JSON"}
		if n.breaker != nil {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	if env.Code != 0 {
		apiErr := &APIError{Status: status, Code: env.Code, Body: string(raw), Msg: "正文服务批量业务错误: " + env.Message}
		if n.breaker != nil && !ShouldRotateDevice(apiErr) {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	out := make(map[string]string, len(env.Data.Chapters))
	for id, item := range env.Data.Chapters {
		if text := extractPayloadText(item); strings.TrimSpace(text) != "" {
			out[id] = text
		}
	}
	if len(out) == 0 {
		return nil, &APIError{Status: status, Body: "", Msg: "正文服务批量返回空正文（可能触发风控）"}
	}
	if n.breaker != nil {
		n.breaker.RecordSuccess()
	}
	return out, nil
}

// SignerDevice 是推送给签名服务的设备信息（附带可选已激活 ContentKey，避免两端重复调 registerkey）。
type SignerDevice struct {
	DeviceID    string `json:"deviceId"`
	InstallID   string `json:"installId"`
	CDID        string `json:"cdid"`
	DeviceBrand string `json:"deviceBrand"`
	DeviceType  string `json:"deviceType"`
	OSVersion   string `json:"osVersion"`
	Resolution  string `json:"resolution"`
	DPI         string `json:"dpi"`
	ContentKey  string `json:"contentKey,omitempty"`
}

// SignerDeviceFromState 将设备池状态转换为推送给 unidbg 的设备载荷。
func SignerDeviceFromState(st *pool.DeviceState) SignerDevice {
	if st == nil {
		return SignerDevice{}
	}
	return SignerDevice{
		DeviceID: st.DeviceID, InstallID: st.InstallID, CDID: st.CDID,
		DeviceBrand: st.Brand, DeviceType: st.Model, OSVersion: st.OSVersion,
		Resolution: st.Resolution, DPI: st.DPI,
	}
}

// SignerDeviceFromSession 将设备会话（含已激活密钥）转换为推送给 unidbg 的载荷。
func SignerDeviceFromSession(sess *pool.Session) SignerDevice {
	if sess == nil {
		return SignerDevice{}
	}
	sd := SignerDeviceFromState(&sess.Device)
	sd.ContentKey = sess.ContentKey
	return sd
}

func (n *NovelService) rotateAndSync(ctx context.Context, p *pool.DevicePool, failedID string, err error) bool {
	if p == nil || !ShouldRotateDevice(err) {
		if ShouldRotateDevice(err) && n.breaker != nil {
			n.breaker.TripOpen("unidbg 命中风控且无备槽可换: " + err.Error())
		}
		return false
	}
	rot, rerr := p.ReportFailure(ctx, failedID, err.Error())
	if rerr != nil || (rot.Action != pool.ActionSwitched && rot.Action != pool.ActionAlreadySwitched) || rot.Session == nil {
		if n.breaker != nil {
			n.breaker.TripOpen("unidbg 命中风控且无法切换新设备: " + err.Error())
		}
		return false
	}
	syncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	uerr := n.UpdateDevice(syncCtx, SignerDeviceFromSession(rot.Session))
	cancel()
	if uerr != nil {
		if n.breaker != nil {
			n.breaker.RecordFailure(uerr.Error())
		}
		return false
	}
	return true
}

func activePoolDeviceID(p *pool.DevicePool) string {
	if p == nil {
		return ""
	}
	if d := p.ActiveDevice(); d != nil {
		return d.DeviceID
	}
	return ""
}

func (n *NovelService) runWithPoolRetry(ctx context.Context, p *pool.DevicePool, op func() error) error {
	attempts := 1
	if p != nil {
		attempts = 2
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		activeID := activePoolDeviceID(p)
		err := op()
		if err == nil {
			if p != nil && activeID != "" {
				p.ReportSuccess(activeID)
			}
			return nil
		}
		if errors.Is(err, errBatchEndpointUnsupported) {
			return err
		}
		lastErr = err
		if i+1 >= attempts {
			if ShouldRotateDevice(err) && n.breaker != nil {
				n.breaker.TripOpen("unidbg 换设备后仍命中风控: " + err.Error())
			}
			return err
		}
		if !n.rotateAndSync(ctx, p, activeID, err) {
			return err
		}
	}
	return lastErr
}

// FetchChapterWithPool 联动设备池取章：命中风控时换设备重试 1 次；换设备仍风控立即触发短期熔断切回纯算。
func (n *NovelService) FetchChapterWithPool(ctx context.Context, p *pool.DevicePool, bookID, chapterID string) (*ChapterResult, error) {
	var out *ChapterResult
	err := n.runWithPoolRetry(ctx, p, func() error {
		res, err := n.FetchChapter(ctx, bookID, chapterID)
		if err != nil {
			return err
		}
		if res == nil || strings.TrimSpace(res.Content) == "" {
			return &APIError{Status: http.StatusOK, Body: "", Msg: "正文服务返回空正文"}
		}
		out = res
		return nil
	})
	return out, err
}

// FetchBatchWithPool 联动设备池批量取章：优先单次批量请求，连续风控立即熔断回退本地批量通道。
func (n *NovelService) FetchBatchWithPool(ctx context.Context, p *pool.DevicePool, bookID string, chapterIDs []string) (map[string]string, error) {
	if !n.batchUnsupported.Load() {
		var batchOut map[string]string
		err := n.runWithPoolRetry(ctx, p, func() error {
			got, e := n.FetchBatch(ctx, bookID, chapterIDs)
			batchOut = got
			return e
		})
		if err == nil && len(batchOut) > 0 {
			return batchOut, nil
		}
		if !errors.Is(err, errBatchEndpointUnsupported) {
			return nil, err
		}
	}

	// 兼容未升级批量端点的旧版签名服务：首章失败立即短路，严禁逐章连撞。
	out := make(map[string]string, len(chapterIDs))
	var firstErr error
	for _, id := range chapterIDs {
		if ctx.Err() != nil || !n.Available() {
			break
		}
		res, err := n.FetchChapterWithPool(ctx, p, bookID, id)
		if err != nil {
			firstErr = err
			break
		}
		if strings.TrimSpace(res.Content) != "" {
			out[id] = res.Content
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// UpdateDevice 让签名服务切换到指定设备。
func (n *NovelService) UpdateDevice(ctx context.Context, dev SignerDevice) error {
	payload, err := json.Marshal(dev)
	if err != nil {
		return err
	}
	raw, status, err := n.doRequest(ctx, http.MethodPost, n.BaseURL+"/api/device", payload)
	if err != nil {
		return err
	}
	if status >= 400 {
		return &APIError{Status: status, Body: string(raw), Msg: "切换签名服务设备失败"}
	}
	return nil
}

// Health 检查服务是否在线，并同步刷新熔断状态。
func (n *NovelService) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.BaseURL+"/api/fq-signature/health", nil)
	if err != nil {
		return err
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("正文服务健康检查失败: HTTP %d", resp.StatusCode)
	}
	if n.breaker != nil {
		n.breaker.RecordSuccess()
	}
	return nil
}
