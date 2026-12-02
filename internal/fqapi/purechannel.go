package fqapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/resilience"
)

const (
	pureUA = "com.dragon.read/66732 (Linux; U; Android 10; zh_CN; Pixel 4 XL; Build/QD1A.190821.007;tt-ok/3.12.13.4-tiktok)"

	pureFullURL  = "https://reading.snssdk.com/reading/reader/full/v/"
	pureBatchURL = "https://api5-normal-sinfonlineb.fqnovel.com/reading/reader/batch_full/v"

	privilegeVersionCode = "63932"
	privilegeVersionName = "6.3.9.32"
	privilegeID          = "7210376203117531962"
	privilegeAmount      = 2592000

	sameDeviceRetryDelay = 300 * time.Millisecond
)

var privilegeAddURL = "https://api5-normal-sinfonlinea.fqnovel.com/reading/user/privilege/add/v"

// withDeviceSession 获取不可变设备会话并执行请求；命中设备封禁或风控时自动轮换/重试。
//
// 关键修正：
//   - 每次重试都携带当前会话的不可变 Device + ContentKey，彻底消除跨轮换旧密钥错配；
//   - 当池子无备槽且返回 ActionRetrySame 时短暂退避后再试，确保能完整覆盖阈值判定与自动切换；
//   - 上报失败时精确传递 failedDeviceID，避免并发请求误伤已经切换的新设备。
func (c *Client) withDeviceSession(ctx context.Context, attempts int, fn func(sess *pool.Session) error) error {
	if attempts < 1 {
		attempts = 1
	}
	p := c.poolRef()
	sess, err := c.acquireSession(ctx, p)
	if err != nil {
		return err
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = fn(sess)
		if err == nil {
			if p != nil {
				p.ReportSuccess(sess.Device.DeviceID)
			}
			return nil
		}
		lastErr = err

		if p == nil || !ShouldRotateDevice(err) {
			return err
		}

		res, rerr := p.ReportFailure(ctx, sess.Device.DeviceID, err.Error())
		if rerr != nil {
			if errors.Is(rerr, pool.ErrExhausted) {
				return fmt.Errorf("%w: %w", pool.ErrExhausted, err)
			}
			return fmt.Errorf("%w（换设备后仍失败: %v）", err, rerr)
		}

		switch res.Action {
		case pool.ActionSwitched, pool.ActionAlreadySwitched:
			if res.Session != nil {
				sess = res.Session
				continue
			}
			return err
		case pool.ActionRetrySame:
			if sleepErr := resilience.SleepContext(ctx, sameDeviceRetryDelay); sleepErr != nil {
				return sleepErr
			}
			// 重试前刷新密钥（失败已清空缓存密钥）
			nextSess, aerr := p.Acquire(ctx)
			if aerr != nil {
				return fmt.Errorf("%w（重激活失败: %v）", err, aerr)
			}
			sess = nextSess
			continue
		default:
			return err
		}
	}
	return lastErr
}

func (c *Client) acquireSession(ctx context.Context, p *pool.DevicePool) (*pool.Session, error) {
	if p != nil {
		return p.Acquire(ctx)
	}
	if err := c.EnsureKey(ctx); err != nil {
		return nil, err
	}
	dev := c.Device()
	key := c.ContentKey()
	if dev == nil || key == "" {
		return nil, errors.New("设备或内容密钥未就绪")
	}
	return &pool.Session{
		SlotIndex:  0,
		Device:     *stateFromDevice(dev),
		ContentKey: key,
	}, nil
}

// FetchContentPure 取单章正文（纯算通道，自动设备轮询与异常切换）。
func (c *Client) FetchContentPure(ctx context.Context, bookID, itemID string) (string, error) {
	var plain string
	err := c.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
		p, err := c.fetchContentPureOnce(ctx, sess, bookID, itemID)
		if err == nil {
			plain = p
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return plain, nil
}

func (c *Client) fetchContentPureOnce(ctx context.Context, sess *pool.Session, bookID, itemID string) (string, error) {
	dev := deviceFromState(&sess.Device)
	if dev == nil || sess.ContentKey == "" {
		return "", errors.New("设备或内容密钥未就绪")
	}

	// 1) 单章端点
	raw, err := c.pureGet(ctx, pureContentURL(dev.DeviceID, itemID), dev.Cookie())
	if err == nil {
		if enc := contentField(raw, ""); enc != "" {
			if plain, derr := DecryptChapter(enc, sess.ContentKey); derr == nil && strings.TrimSpace(plain) != "" {
				return plain, nil
			}
		}
	}
	firstErr := err

	// 2) 批量端点（同一套参数作为单章端点兜底）
	raw2, err2 := c.pureGet(ctx, pureBatchContentURL(dev.DeviceID, bookID, itemID), dev.Cookie())
	if err2 != nil {
		if firstErr != nil {
			return "", fmt.Errorf("单章: %w / 批量: %w", firstErr, err2)
		}
		return "", err2
	}
	if enc := contentField(raw2, itemID); enc != "" {
		if plain, derr := DecryptChapter(enc, sess.ContentKey); derr == nil && strings.TrimSpace(plain) != "" {
			return plain, nil
		}
	}
	if firstErr != nil {
		return "", fmt.Errorf("纯算通道无正文: %w", firstErr)
	}
	return "", errors.New("纯算通道返回空正文")
}

func pureContentURL(deviceID, itemID string) string {
	q := url.Values{}
	q.Set("aid", aid)
	q.Set("app_name", appName)
	q.Set("channel", "0")
	q.Set("device_platform", devicePlatform)
	q.Set("device_id", deviceID)
	q.Set("device_type", "Honor10")
	q.Set("item_id", itemID)
	q.Set("os_version", "0")
	q.Set("version_code", "66.9")
	return pureFullURL + "?" + q.Encode()
}

func pureBatchContentURL(deviceID, bookID, itemIDs string) string {
	if bookID == "" {
		bookID = "0"
	}
	q := url.Values{}
	q.Set("aid", aid)
	q.Set("app_name", appName)
	q.Set("channel", "0")
	q.Set("device_platform", devicePlatform)
	q.Set("device_id", deviceID)
	q.Set("device_type", "Honor10")
	q.Set("os_version", "0")
	q.Set("version_code", "66.9")
	q.Set("book_id", bookID)
	q.Set("item_ids", itemIDs)
	q.Set("novel_text_type", "1")
	q.Set("req_type", "1")
	return pureBatchURL + "?" + q.Encode()
}

func (c *Client) pureGet(ctx context.Context, target, cookie string) ([]byte, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	q, _ := url.ParseQuery(u.RawQuery)
	sig := c.signForURL(ctx, target, q, cookie, nil)

	hdr := map[string]string{
		"User-Agent":      pureUA,
		"Accept-Encoding": "gzip",
	}
	if cookie != "" {
		hdr["Cookie"] = cookie
	}
	for k, v := range sig {
		hdr[k] = v
	}

	raw, status, err := c.doRaw(ctx, http.MethodGet, target, hdr, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "内容接口返回错误"}
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "网关返回空响应（签名可能未通过风控）"}
	}
	return raw, nil
}

func contentField(raw []byte, itemID string) string {
	var root struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return ""
	}
	if itemID == "" {
		var d struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal(root.Data, &d); err != nil {
			return ""
		}
		return d.Content
	}
	m := map[string]struct {
		Content string `json:"content"`
	}{}
	if err := json.Unmarshal(root.Data, &m); err != nil {
		return ""
	}
	return m[itemID].Content
}

func (c *Client) keyForDevice(ctx context.Context, dev *Device) (string, error) {
	if k, err := c.registerKeyPureFor(ctx, dev); err == nil && k != "" {
		return k, nil
	}
	return c.registerKeyLegacyFor(ctx, dev)
}

func (c *Client) registerKeyPureFor(ctx context.Context, dev *Device) (string, error) {
	if dev == nil || dev.DeviceID == "" {
		return "", errors.New("设备未注册")
	}
	content, err := registerKeyContentPure(dev.DeviceID)
	if err != nil {
		return "", err
	}
	payload := fmt.Sprintf(`{"content":%q,"keyver":1}`, content)

	q := url.Values{}
	q.Set("aid", aid)
	q.Set("app_name", appName)
	q.Set("channel", "0")
	q.Set("device_id", dev.DeviceID)
	q.Set("device_platform", devicePlatform)
	q.Set("iid", dev.InstallID)
	q.Set("os_version", "0")
	q.Set("version_code", "6.1.5.32")
	q.Set("version_name", "6.1.5.32")

	target := keyURL + "?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":      "com.dragon.read",
		"Accept-Encoding": "gzip",
	}
	for k, v := range c.signForURL(ctx, target, q, dev.Cookie(), []byte(payload)) {
		hdr[k] = v
	}

	raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, []byte(payload))
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "", &APIError{Status: status, Msg: "registerkey 空响应"}
	}
	var kr struct {
		Data struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &kr); err != nil || kr.Data.Key == "" {
		return "", &APIError{Status: status, Body: string(raw), Msg: "内容密钥申请失败"}
	}
	return decryptContentKey(kr.Data.Key)
}

// ActivatePremium 给指定设备挂 30 天阅读权益（可选步骤，失败可忽略）。
func (c *Client) ActivatePremium(ctx context.Context, st *pool.DeviceState) (int64, error) {
	if st == nil || st.DeviceID == "" {
		return 0, fmt.Errorf("设备未注册")
	}
	model := st.Model
	if model == "" {
		model = "Pixel 4 XL"
	}
	q := url.Values{}
	q.Set("aid", aid)
	q.Set("app_name", appName)
	q.Set("channel", "0")
	q.Set("device_id", st.DeviceID)
	q.Set("device_platform", devicePlatform)
	q.Set("device_type", model)
	q.Set("iid", st.InstallID)
	q.Set("os_version", "0")
	q.Set("version_code", privilegeVersionCode)
	q.Set("version_name", privilegeVersionName)
	q.Set("manifest_version_code", privilegeVersionCode)
	q.Set("update_version_code", privilegeVersionCode)

	payload := fmt.Sprintf(
		`{"add_count_daily":0,"amount":%d,"privilege_id":%s,"from":8,"unique_key":"%d"}`,
		privilegeAmount, privilegeID, time.Now().UnixMilli(),
	)

	target := privilegeAddURL + "?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":      "com.dragon.read",
		"Accept-Encoding": "gzip",
		"Content-Type":    "application/json; charset=utf-8",
	}
	for k, v := range c.signForURL(ctx, target, q, "", []byte(payload)) {
		hdr[k] = v
	}

	raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, []byte(payload))
	if err != nil {
		return 0, err
	}
	if status >= 400 {
		return 0, &APIError{Status: status, Body: string(raw), Msg: "权益接口返回错误"}
	}
	if len(raw) == 0 {
		return 0, &APIError{Status: status, Msg: "权益接口返回空响应"}
	}

	var jr struct {
		Code int `json:"code"`
		Data struct {
			ExpireTime   json.Number `json:"expire_time"`
			VIPExpire    json.Number `json:"vip_expire_time"`
			PrivilegeEnd json.Number `json:"privilege_end_time"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return 0, &APIError{Status: status, Body: string(raw), Msg: "权益响应解析失败"}
	}
	if jr.Code != 0 {
		return 0, &APIError{Status: status, Body: string(raw), Msg: fmt.Sprintf("权益接口业务错误 code=%d", jr.Code)}
	}
	for _, n := range []json.Number{jr.Data.ExpireTime, jr.Data.VIPExpire, jr.Data.PrivilegeEnd} {
		if v, err := strconv.ParseInt(n.String(), 10, 64); err == nil && v > 0 {
			if v > 1e12 {
				v /= 1000
			}
			return v, nil
		}
	}
	return 0, nil
}
