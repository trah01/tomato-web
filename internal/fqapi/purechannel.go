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
	"github.com/local/fanqieweb/internal/fqapi/signer"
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

// BatchFullDecrypted 使用同一设备会话快照拉取并解密多章正文，命中风控自动切换重试。
func (c *Client) BatchFullDecrypted(ctx context.Context, itemIDs []string, bookID string) (map[string]string, error) {
	if len(itemIDs) == 0 {
		return map[string]string{}, nil
	}
	if bookID == "" {
		bookID = "0"
	}
	var out map[string]string
	err := c.withDeviceSession(ctx, 2, func(sess *pool.Session) error {
		ciphers, err := c.batchFullOnce(ctx, sess, itemIDs, bookID)
		if err != nil {
			return err
		}
		decoded := make(map[string]string, len(ciphers))
		for id, enc := range ciphers {
			if enc == "" {
				continue
			}
			plain, derr := DecryptChapter(enc, sess.ContentKey)
			if derr != nil || strings.TrimSpace(plain) == "" {
				continue
			}
			decoded[id] = plain
		}
		if len(decoded) == 0 {
			return &APIError{Status: http.StatusOK, Body: "", Msg: "批量接口未返回可解密正文"}
		}
		out = decoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FetchContentPure 取单章正文（优先走统一指纹 batch_full，风控时立即换设备而非原地重打）。
func (c *Client) FetchContentPure(ctx context.Context, bookID, itemID string) (string, error) {
	var plain string
	err := c.withDeviceSession(ctx, 2, func(sess *pool.Session) error {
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
	if sess == nil || sess.Device.DeviceID == "" || sess.ContentKey == "" {
		return "", errors.New("设备或内容密钥未就绪")
	}
	if bookID == "" {
		bookID = "0"
	}
	ciphers, err := c.batchFullOnce(ctx, sess, []string{itemID}, bookID)
	if err == nil {
		if enc := ciphers[itemID]; enc != "" {
			if plain, derr := DecryptChapter(enc, sess.ContentKey); derr == nil && strings.TrimSpace(plain) != "" {
				return plain, nil
			}
		}
	} else if ShouldRotateDevice(err) {
		return "", err
	}

	enc, err2 := c.fullSingleOnce(ctx, sess, itemID)
	if err2 != nil {
		if err != nil {
			return "", fmt.Errorf("批量: %w / 单章: %w", err, err2)
		}
		return "", err2
	}
	plain, derr := DecryptChapter(enc, sess.ContentKey)
	if derr != nil || strings.TrimSpace(plain) == "" {
		return "", &APIError{Status: http.StatusOK, Body: "", Msg: "纯算通道未返回可解密正文"}
	}
	return plain, nil
}

func (c *Client) batchFullOnce(ctx context.Context, sess *pool.Session, itemIDs []string, bookID string) (map[string]string, error) {
	dev := deviceFromState(&sess.Device)
	if dev == nil {
		return nil, errors.New("设备未注册")
	}
	q := dev.ReaderQuery(map[string]string{
		"book_id":         bookID,
		"item_ids":        strings.Join(itemIDs, ","),
		"novel_text_type": "1",
		"req_type":        "1",
		"key_register_ts": "0",
	})
	target := pureBatchURL + "?" + q.Encode()
	hdr := dev.ReaderHeaders()
	c.signRequest(ctx, target, q, hdr, nil)

	raw, status, err := c.doRaw(ctx, http.MethodGet, target, hdr, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "批量接口返回错误"}
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "网关返回空响应（签名未通过风控）"}
	}

	var jr struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "响应解析失败"}
	}
	if jr.Code != 0 {
		return nil, &APIError{
			Status: status,
			Code:   jr.Code,
			Body:   string(raw),
			Msg:    fmt.Sprintf("业务错误 code=%d %s", jr.Code, jr.Message),
		}
	}
	var byID map[string]struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(jr.Data, &byID); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "批量正文结构解析失败"}
	}
	out := make(map[string]string, len(byID))
	for id, v := range byID {
		if v.Content != "" {
			out[id] = v.Content
		}
	}
	if len(out) == 0 {
		return nil, &APIError{Status: status, Body: "", Msg: "批量接口返回空正文（可能命中风控）"}
	}
	return out, nil
}

func (c *Client) fullSingleOnce(ctx context.Context, sess *pool.Session, itemID string) (string, error) {
	dev := deviceFromState(&sess.Device)
	if dev == nil {
		return "", errors.New("设备未注册")
	}
	q := dev.ReaderQuery(map[string]string{"item_id": itemID})
	target := pureFullURL + "?" + q.Encode()
	hdr := dev.ReaderHeaders()
	c.signRequest(ctx, target, q, hdr, nil)

	raw, status, err := c.doRaw(ctx, http.MethodGet, target, hdr, nil)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		return "", &APIError{Status: status, Body: string(raw), Msg: "单章接口返回错误"}
	}
	if len(raw) == 0 {
		return "", &APIError{Status: status, Msg: "网关返回空响应（签名可能未通过风控）"}
	}
	var jr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return "", &APIError{Status: status, Body: string(raw), Msg: "单章响应解析失败"}
	}
	if jr.Code != 0 {
		return "", &APIError{
			Status: status,
			Code:   jr.Code,
			Body:   string(raw),
			Msg:    fmt.Sprintf("单章业务错误 code=%d %s", jr.Code, jr.Message),
		}
	}
	if jr.Data.Content == "" {
		return "", &APIError{Status: status, Body: "", Msg: "单章接口返回空密文"}
	}
	return jr.Data.Content, nil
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

	q := dev.ReaderQuery(nil)
	target := keyURL + "?" + q.Encode()
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		hdr := dev.ReaderHeaders()
		hdr["Content-Type"] = "application/json; charset=utf-8"
		hdr["Content-Encoding"] = "gzip"
		c.signRequest(ctx, target, q, hdr, compressed)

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

func (c *Client) registerKeyLegacyFor(ctx context.Context, dev *Device) (string, error) {
	if dev == nil || dev.DeviceID == "" {
		return "", errors.New("设备未注册")
	}
	content, err := codec.RegisterKeyContentLegacy(dev.DeviceID)
	if err != nil {
		return "", err
	}
	payload := fmt.Sprintf(`{"content":%q,"keyver":1}`, content)
	q := url.Values{"aid": {aid}, "device_id": {dev.DeviceID}, "iid": {dev.InstallID}, "version_name": {cnVersionName}}
	target := keyURL + "?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":      dev.AppUA(),
		"Content-Type":    "application/x-www-form-urlencoded",
		"x-ss-req-ticket": formatInt64(time.Now().UnixMilli()),
		"x-ss-stub":       strings.ToUpper(signer.MD5Hex(payload)),
	}
	if ck := dev.Cookie(); ck != "" {
		hdr["Cookie"] = ck
	}
	c.signRequest(ctx, target, q, hdr, []byte(payload))

	raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, []byte(payload))
	if err != nil {
		return "", err
	}
	var kr struct {
		Data struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &kr); err != nil || kr.Data.Key == "" {
		return "", &APIError{Status: status, Body: string(raw), Msg: "内容密钥申请失败"}
	}
	return codec.DecryptContentKey(kr.Data.Key)
}
