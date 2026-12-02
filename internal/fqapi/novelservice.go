package fqapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// NovelService 是本机 unidbg 签名/正文服务（signer-java）的客户端。
//
// 之所以单独做成一个正文通道：签名服务内部已经完成
//
//	设备注册 → 内容密钥申请 → 七件套签名 → 拉取 → AES 解密 → 去混淆
//
// 直接返回可读文本，且 typeofDevice 与密钥都在侧车进程里，不受本进程设备池影响。
// 纯算通道命中风控时，这条通道是最直接的替代。
//
// 相关端点：
//
//	GET  /api/fqnovel/chapter/{bookId}/{chapterId}
//	GET  /api/fq-signature/health
//	POST /api/device
type NovelService struct {
	BaseURL string
	Client  *http.Client
}

// NewNovelService 创建正文服务客户端。timeout <= 0 时用 90 秒（单章上游可能较慢）。
func NewNovelService(baseURL string, timeout time.Duration) *NovelService {
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	return &NovelService{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: timeout},
	}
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

// normalizeParagraphs 把单换行分隔的行统一成空行分隔的段落。
//
// 服务返回的 txtContent 每段之间是单个 \n；前端与 TXT 都按 \n\n 切段。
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

// FetchChapter 取单章正文（已解密、已去混淆）。
func (n *NovelService) FetchChapter(ctx context.Context, bookID, chapterID string) (*ChapterResult, error) {
	u := fmt.Sprintf("%s/api/fqnovel/chapter/%s/%s",
		n.BaseURL, url.PathEscape(bookID), url.PathEscape(chapterID))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("正文服务不可达: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文服务返回错误"}
	}

	var env chapterEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文服务响应非 JSON"}
	}
	if env.Code != 0 {
		return nil, &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "正文服务业务错误: " + env.Message}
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

	return &ChapterResult{
		ChapterID: firstNonEmptyStr(env.Data.ChapterID, chapterID),
		BookID:    firstNonEmptyStr(env.Data.BookID, bookID),
		Title:     env.Data.Title,
		Content:   content,
		WordCount: env.Data.WordCount,
	}, nil
}

// SignerDevice 是推送给签名服务的设备信息。
//
// 签名服务自己持有一份设备身份；设备被限流后，可以把这里注册的新设备推过去，
// 让它的 device_id 与内容密钥一起切换。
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

// Health 检查服务是否在线。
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
	return nil
}
