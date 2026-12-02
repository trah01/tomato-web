package fqapi

import (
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

// ErrCircuitOpen 表示某条通道当前处于熔断状态，调用方应直接切换到下一保底通道。
var ErrCircuitOpen = errors.New("通道已熔断，跳过")

// NovelService 是本机 unidbg 签名/正文服务（signer-java）的客户端。
//
// 内置熔断器：服务不可达或连续异常时立即熔断，让 ChapterSource 0ms 切回纯算保底，
// 冷却结束后自动半开探测恢复。
type NovelService struct {
	BaseURL string
	Client  *http.Client
	breaker *resilience.CircuitBreaker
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

type chapterEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		ChapterID  string `json:"chapterId"`
		BookID     string `json:"bookId"`
		Title      string `json:"title"`
		RawContent string `json:"rawContent"`
		TxtContent string `json:"txtContent"`
		WordCount  int    `json:"wordCount"`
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

// FetchChapter 取单章正文（已解密、已去混淆），受熔断器保护。
func (n *NovelService) FetchChapter(ctx context.Context, bookID, chapterID string) (*ChapterResult, error) {
	if n.breaker != nil && !n.breaker.Allow() {
		return nil, fmt.Errorf("正文服务%w", ErrCircuitOpen)
	}

	u := fmt.Sprintf("%s/api/fqnovel/chapter/%s/%s",
		n.BaseURL, url.PathEscape(bookID), url.PathEscape(chapterID))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		if n.breaker != nil && ctx.Err() == nil {
			n.breaker.RecordFailure(err.Error())
		}
		return nil, fmt.Errorf("正文服务不可达: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		apiErr := &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文服务返回错误"}
		if n.breaker != nil && resp.StatusCode >= 500 {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}

	var env chapterEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		apiErr := &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文服务响应非 JSON"}
		if n.breaker != nil {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}
	if env.Code != 0 {
		apiErr := &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文服务业务错误: " + env.Message}
		if n.breaker != nil {
			n.breaker.RecordFailure(apiErr.Error())
		}
		return nil, apiErr
	}

	content := env.Data.TxtContent
	if strings.TrimSpace(content) == "" {
		content = CleanContent(env.Data.RawContent)
	} else {
		content = normalizeParagraphs(content)
	}
	if strings.TrimSpace(content) == "" {
		return nil, &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文为空"}
	}

	if n.breaker != nil {
		n.breaker.RecordSuccess()
	}
	chID := env.Data.ChapterID
	if chID == "" {
		chID = chapterID
	}
	bID := env.Data.BookID
	if bID == "" {
		bID = bookID
	}
	return &ChapterResult{
		ChapterID: chID,
		BookID:    bID,
		Title:     env.Data.Title,
		Content:   content,
		WordCount: env.Data.WordCount,
	}, nil
}

// SignerDevice 是推送给签名服务的设备信息。
type SignerDevice struct {
	DeviceID    string `json:"deviceId"`
	InstallID   string `json:"installId"`
	CDID        string `json:"cdid"`
	DeviceBrand string `json:"deviceBrand"`
	DeviceType  string `json:"deviceType"`
	OSVersion   string `json:"osVersion"`
	Resolution  string `json:"resolution"`
	DPI         string `json:"dpi"`
}

// UpdateDevice 让签名服务切换到指定设备。
func (n *NovelService) UpdateDevice(ctx context.Context, dev SignerDevice) error {
	payload, err := json.Marshal(dev)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.BaseURL+"/api/device", strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.Client.Do(req)
	if err != nil {
		return fmt.Errorf("正文服务不可达: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "切换签名服务设备失败"}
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
