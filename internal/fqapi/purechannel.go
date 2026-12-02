package fqapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/codec"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/resilience"
)

const (
	pureFullURL          = "https://reading.snssdk.com/reading/reader/full/v/"
	pureBatchURL         = "https://api5-normal-sinfonlineb.fqnovel.com/reading/reader/batch_full/v"
	sameDeviceRetryDelay = 300 * time.Millisecond
)

// withDeviceSession 获取不可变设备会话并执行请求；命中设备封禁或风控时自动轮换/重试。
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

	raw, err := c.pureGet(ctx, pureContentURL(dev.DeviceID, itemID))
	if err == nil {
		if enc := contentField(raw, ""); enc != "" {
			if plain, derr := DecryptChapter(enc, sess.ContentKey); derr == nil && strings.TrimSpace(plain) != "" {
				return plain, nil
			}
		}
	}
	firstErr := err

	raw2, err2 := c.pureGet(ctx, pureBatchContentURL(dev.DeviceID, bookID, itemID))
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
	q := url.Values{
		"aid": {aid}, "app_name": {appName}, "channel": {"0"},
		"device_platform": {devicePlatform}, "device_id": {deviceID},
		"device_type": {"Honor10"}, "item_id": {itemID},
		"os_version": {"0"}, "version_code": {"66.9"},
	}
	return pureFullURL + "?" + q.Encode()
}

func pureBatchContentURL(deviceID, bookID, itemIDs string) string {
	if bookID == "" {
		bookID = "0"
	}
	q := url.Values{
		"aid": {aid}, "app_name": {appName}, "channel": {"0"},
		"device_platform": {devicePlatform}, "device_id": {deviceID},
		"device_type": {"Honor10"}, "os_version": {"0"}, "version_code": {"66.9"},
		"book_id": {bookID}, "item_ids": {itemIDs}, "novel_text_type": {"1"}, "req_type": {"1"},
	}
	return pureBatchURL + "?" + q.Encode()
}

func (c *Client) pureGet(ctx context.Context, target string) ([]byte, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	q, _ := url.ParseQuery(u.RawQuery)
	sig := c.signForURL(ctx, target, q, "", nil)

	hdr := map[string]string{
		"User-Agent":      appReadUA,
		"Accept-Encoding": "gzip",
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

// registerKeyPureFor 对齐 tomato-supermarket：gzip 压缩 {"content":"..."} + x-gorgon 签名。
func (c *Client) registerKeyPureFor(ctx context.Context, dev *Device) (string, error) {
	if dev == nil || dev.DeviceID == "" {
		return "", errors.New("设备未注册")
	}
	content, err := codec.RegisterKeyContentPure(dev.DeviceID)
	if err != nil {
		return "", err
	}
	postJSON, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		return "", err
	}
	compressed, err := codec.GzipBytes(postJSON)
	if err != nil {
		return "", err
	}

	q := url.Values{
		"aid": {aid}, "app_name": {appName}, "channel": {"0"},
		"device_id": {dev.DeviceID}, "device_platform": {devicePlatform},
		"iid": {dev.InstallID}, "os_version": {"0"},
		"version_code": {"6.1.5.32"}, "version_name": {"6.1.5.32"},
	}

	target := keyURL + "?" + q.Encode()
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		hdr := map[string]string{
			"User-Agent":       appReadUA,
			"Content-Encoding": "gzip",
			"Accept-Encoding":  "gzip",
		}
		for k, v := range c.signForURLWithGorgon(ctx, target, q, "", compressed) {
			hdr[k] = v
		}
		raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, compressed)
		if err != nil {
			lastErr = err
			_ = resilience.SleepContext(ctx, 500*time.Millisecond)
			continue
		}
		if len(raw) == 0 {
			lastErr = &APIError{Status: status, Msg: "registerkey 空响应"}
			_ = resilience.SleepContext(ctx, 500*time.Millisecond)
			continue
		}
		var kr struct {
			Data struct {
				Key string `json:"key"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &kr); err != nil || kr.Data.Key == "" {
			lastErr = &APIError{Status: status, Body: string(raw), Msg: "内容密钥申请失败"}
			_ = resilience.SleepContext(ctx, 500*time.Millisecond)
			continue
		}
		return codec.DecryptContentKey(kr.Data.Key)
	}
	return "", lastErr
}
