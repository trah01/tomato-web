package fqapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/web"
)

// 正文来源标识（返回给前端展示与排障用）。
const (
	SourceNovelService = "novel-service" // unidbg 正文服务（签名齐全）
	SourcePureSign     = "pure-sign"     // 纯算签名 + App 内容接口
	SourceFullMget     = "full-mget"     // novelfm DH 握手纯算保底通道
	SourceAppChannel   = "app-channel"   // App 批量接口备用参数
	SourceWebChannel   = "web-channel"   // 网页接口（免签兜底）
)

const previewLimit = 120

// ErrorKind 精确区分失败类别，指导设备切换、通道降级与全局冷却决策。
type ErrorKind int

const (
	ErrKindUnknown ErrorKind = iota
	ErrKindDeviceBlocked
	ErrKindRateLimited
	ErrKindUpstreamDown
	ErrKindLockedPreview
)

var rateHints = []string{"风控", "限流", "ILLEGAL_ACCESS", "非法访问", "设备需更新"}

// ClassifyError 对上游异常进行分类。
func ClassifyError(err error) ErrorKind {
	if err == nil {
		return ErrKindUnknown
	}
	if errors.Is(err, ErrCircuitOpen) {
		return ErrKindUpstreamDown
	}
	if errors.Is(err, pool.ErrExhausted) {
		return ErrKindRateLimited
	}
	var ae *APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Status == http.StatusForbidden:
			return ErrKindDeviceBlocked
		case ae.Status == http.StatusTooManyRequests:
			return ErrKindRateLimited
		case ae.Status >= 500:
			return ErrKindUpstreamDown
		case strings.TrimSpace(ae.Body) == "" && ae.Status >= 200 && ae.Status < 300:
			return ErrKindDeviceBlocked
		case containsRateHint(ae.Msg) || containsRateHint(ae.Body):
			return ErrKindRateLimited
		}
	}
	var we *web.APIError
	if errors.As(err, &we) {
		if we.Status >= 500 {
			return ErrKindUpstreamDown
		}
		if we.Status == http.StatusForbidden {
			return ErrKindDeviceBlocked
		}
		if we.Status == http.StatusTooManyRequests || containsRateHint(we.Msg) || containsRateHint(we.Body) {
			return ErrKindRateLimited
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return ErrKindUpstreamDown
	}
	msg := err.Error()
	if strings.Contains(msg, "不可达") || strings.Contains(msg, "connection refused") {
		return ErrKindUpstreamDown
	}
	if strings.Contains(msg, "403") {
		return ErrKindDeviceBlocked
	}
	if containsRateHint(msg) {
		return ErrKindRateLimited
	}
	return ErrKindUnknown
}

// ShouldRotateDevice 判断错误是否应触发设备池轮换（网络宕机/5xx 不惩罚健康设备）。
func ShouldRotateDevice(err error) bool {
	k := ClassifyError(err)
	return k == ErrKindDeviceBlocked || k == ErrKindRateLimited
}

// SourceError 汇总所有通道的失败原因，并精确标记是否命中番茄风控限流。
type SourceError struct {
	Reasons     []string
	RateLimited bool
}

func (e *SourceError) Error() string {
	if len(e.Reasons) == 0 {
		return "章节取数失败"
	}
	return strings.Join(e.Reasons, " / ")
}

// IsRateLimited 判断错误是否真正表示番茄侧风控限流（锁章预览、远程签名服务 5xx 不计入限流）。
func IsRateLimited(err error) bool {
	if err == nil {
		return false
	}
	var se *SourceError
	if errors.As(err, &se) {
		return se.RateLimited
	}
	k := ClassifyError(err)
	return k == ErrKindRateLimited || k == ErrKindDeviceBlocked
}

func containsRateHint(s string) bool {
	for _, k := range rateHints {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// ChapterSource 把章节取数与多级保底切换集中在一处：
//
//	1) unidbg 正文服务（内置熔断器；strict 模式下不回退本地通道）
//	2) 纯算签名通道（full/v + batch_full/v，自动设备轮询与异常切换）
//	3) novelfm DH 握手通道（full/mget/v1，不依赖 registerkey）
//	4) App 批量备用通道（同一会话原子解密）
//	5) 网页免签保底通道
type ChapterSource struct {
	Local   *Client
	Decoder interface{ Decode(string) string }

	mu          sync.RWMutex
	novel       *NovelService
	strictNovel bool
}

// NewChapterSource 创建取章器。
func NewChapterSource(local *Client, decoder interface{ Decode(string) string }) *ChapterSource {
	return &ChapterSource{Local: local, Decoder: decoder}
}

// SetNovel 挂上 unidbg 正文服务通道（非严格模式，失败自动回退纯算）；传 nil 取消。
func (cs *ChapterSource) SetNovel(n *NovelService) {
	cs.SetNovelMode(n, false)
}

// SetNovelMode 运行时热更新 unidbg 正文服务与是否严格只走远程。
func (cs *ChapterSource) SetNovelMode(n *NovelService, strict bool) {
	cs.mu.Lock()
	cs.novel = n
	cs.strictNovel = strict && n != nil
	cs.mu.Unlock()
}

func (cs *ChapterSource) novelConfig() (*NovelService, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.novel, cs.strictNovel
}

func (cs *ChapterSource) localPool() *pool.DevicePool {
	if cs.Local == nil {
		return nil
	}
	return cs.Local.poolRef()
}

// Fetch 依次尝试各通道，返回已解密、已做字体还原的正文与来源。
func (cs *ChapterSource) Fetch(ctx context.Context, bookID, itemID string) (string, string, error) {
	fail := &SourceError{}
	novel, strictNovel := cs.novelConfig()
	if cs.Local == nil && novel == nil {
		return "", "", &SourceError{Reasons: []string{"未配置数据源"}}
	}

	// 1) unidbg 正文服务（命中风控/空正文时自动联动设备池切槽并重试）
	if novel != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		res, err := novel.FetchChapterWithPool(ctx, cs.localPool(), bookID, itemID)
		switch {
		case err != nil:
			fail.Reasons = append(fail.Reasons, "正文服务: "+err.Error())
			fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
		case strings.TrimSpace(res.Content) == "":
			fail.Reasons = append(fail.Reasons, "正文服务: 正文为空")
		default:
			return cs.decode(res.Content), SourceNovelService, nil
		}
		if strictNovel {
			return "", "", fail
		}
	}
	if cs.Local == nil {
		return "", "", fail
	}

	// 2) 纯算签名通道（full/v + batch_full/v）
	poolExhausted := false
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	html, err := cs.Local.FetchContentPure(ctx, bookID, itemID)
	if err != nil {
		fail.Reasons = append(fail.Reasons, "纯算通道: "+err.Error())
		fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
		poolExhausted = errors.Is(err, pool.ErrExhausted)
	} else if cleaned := CleanContent(html); strings.TrimSpace(cleaned) != "" {
		return cs.decode(cleaned), SourcePureSign, nil
	} else {
		fail.Reasons = append(fail.Reasons, "纯算通道: 正文为空")
	}

	// 3) novelfm DH 握手保底（不依赖 registerkey，bookId 存在且设备池未耗尽时启用）
	if !poolExhausted && bookID != "" && ctx.Err() == nil {
		got, err := cs.Local.FetchContentFullMget(ctx, bookID, []string{itemID})
		if err != nil {
			fail.Reasons = append(fail.Reasons, "DH通道: "+err.Error())
			fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
			poolExhausted = poolExhausted || errors.Is(err, pool.ErrExhausted)
		} else if plain := got[itemID]; plain != "" {
			if cleaned := CleanContent(plain); strings.TrimSpace(cleaned) != "" {
				return cs.decode(cleaned), SourceFullMget, nil
			}
		}
	}

	// 4) App 批量备用通道
	if !poolExhausted && ctx.Err() == nil {
		plains, err := cs.Local.BatchFullDecrypted(ctx, []string{itemID}, bookID)
		if err != nil {
			fail.Reasons = append(fail.Reasons, "App 通道: "+err.Error())
			fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
		} else if plain := plains[itemID]; plain != "" {
			if cleaned := CleanContent(plain); strings.TrimSpace(cleaned) != "" {
				return cs.decode(cleaned), SourceAppChannel, nil
			}
		}
	}

	// 5) 网页免签保底通道
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if cs.Local.Web() != nil {
		webHTML, locked, err := cs.Local.Web().Chapter(ctx, itemID)
		if err != nil {
			fail.Reasons = append(fail.Reasons, "网页通道: "+err.Error())
			fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
		} else {
			cleaned := CleanContent(webHTML)
			switch {
			case strings.TrimSpace(cleaned) == "":
				fail.Reasons = append(fail.Reasons, "网页通道: 正文为空")
			case locked && len([]rune(cleaned)) < previewLimit:
				fail.Reasons = append(fail.Reasons, "网页通道: 该章节仅返回预览")
			default:
				return cs.decode(cleaned), SourceWebChannel, nil
			}
		}
	}

	return "", "", fail
}

// FetchBatch 批量取章，返回「itemId → 已清洗正文」与主要来源。
func (cs *ChapterSource) FetchBatch(ctx context.Context, bookID string, itemIDs []string) (map[string]string, string, error) {
	if len(itemIDs) == 0 {
		return map[string]string{}, SourceAppChannel, nil
	}
	novel, strictNovel := cs.novelConfig()
	if cs.Local == nil && novel == nil {
		return nil, "", &SourceError{Reasons: []string{"未配置数据源"}}
	}

	out := make(map[string]string, len(itemIDs))
	fail := &SourceError{}
	source := ""

	// 1) unidbg 正文服务逐章取；服务熔断/宕机立即短路，风控自动联动换设备。
	if novel != nil {
		devPool := cs.localPool()
		for _, id := range itemIDs {
			if ctx.Err() != nil {
				break
			}
			if !novel.Available() {
				fail.Reasons = append(fail.Reasons, "正文服务: 通道已熔断，跳过剩余批量章节")
				break
			}
			res, err := novel.FetchChapterWithPool(ctx, devPool, bookID, id)
			if err != nil {
				fail.Reasons = append(fail.Reasons, "正文服务: "+err.Error())
				fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
				if ClassifyError(err) == ErrKindUpstreamDown || !novel.Available() {
					break
				}
				continue
			}
			text := cs.decode(res.Content)
			if strings.TrimSpace(text) == "" {
				continue
			}
			out[id] = text
			source = SourceNovelService
		}
		if strictNovel {
			if len(out) > 0 {
				return out, source, nil
			}
			return nil, "", fail
		}
	}

	// 2) 缺失章节走 batch_full + full/mget DH 保底
	if cs.Local != nil && ctx.Err() == nil {
		collectMissing := func() []string {
			missing := make([]string, 0, len(itemIDs))
			for _, id := range itemIDs {
				if _, ok := out[id]; !ok {
					missing = append(missing, id)
				}
			}
			return missing
		}

		if missing := collectMissing(); len(missing) > 0 {
			got, err := cs.Local.BatchFullDecrypted(ctx, missing, bookID)
			if err != nil {
				fail.Reasons = append(fail.Reasons, "批量通道: "+err.Error())
				fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
			} else {
				for id, plain := range got {
					if text := cs.decode(CleanContent(plain)); strings.TrimSpace(text) != "" {
						out[id] = text
						if source == "" {
							source = SourceAppChannel
						}
					}
				}
			}
		}

		if missing := collectMissing(); len(missing) > 0 && bookID != "" && ctx.Err() == nil {
			got, err := cs.Local.FetchContentFullMget(ctx, bookID, missing)
			if err != nil {
				fail.Reasons = append(fail.Reasons, "DH批量通道: "+err.Error())
				fail.RateLimited = fail.RateLimited || ShouldRotateDevice(err)
			} else {
				for id, plain := range got {
					if text := cs.decode(CleanContent(plain)); strings.TrimSpace(text) != "" {
						out[id] = text
						if source == "" {
							source = SourceFullMget
						}
					}
				}
			}
		}
	}

	if len(out) == 0 {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if len(fail.Reasons) == 0 {
			fail.Reasons = append(fail.Reasons, "批量接口未返回可用正文")
		}
		return nil, "", fail
	}
	return out, source, nil
}

func (cs *ChapterSource) decode(s string) string {
	if cs.Decoder == nil {
		return s
	}
	return cs.Decoder.Decode(s)
}

// ---- 正文清洗 ----

var (
	reTags     = regexp.MustCompile(`<[^>]+>`)
	reSpaces   = regexp.MustCompile(`[ \t\p{Zs}]+`)
	rePGCVoice = regexp.MustCompile(`\{!--\s*PGC_VOICE:.*?--\}`)
	reFmAsr    = regexp.MustCompile(`(?s)<[^>]*novel-fm-asr[^>]*>.*?</[^>]+>`)
)

// CleanContent 把章节 HTML 清洗成纯文本段落。
func CleanContent(html string) string {
	s := reFmAsr.ReplaceAllString(html, "")
	s = rePGCVoice.ReplaceAllString(s, "")
	for _, tag := range []string{"</p>", "</div>", "<br>", "<br/>", "<br />"} {
		s = strings.ReplaceAll(s, tag, "\n")
	}
	s = reTags.ReplaceAllString(s, "")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`).Replace(s)
	s = reSpaces.ReplaceAllString(s, "")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n\n")
}

// StripTitlePrefix 去掉正文开头重复的章节标题。
func StripTitlePrefix(title, content string) string {
	want := strings.Join(strings.Fields(title), "")
	if want == "" || content == "" {
		return content
	}
	ti := 0
	i := 0
	for ; i < len(content) && ti < len(want); i++ {
		c := content[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		if c != want[ti] {
			return content
		}
		ti++
	}
	if ti < len(want) {
		return content
	}
	return strings.TrimLeft(content[i:], " \t\r\n\u3000\u00a0")
}
