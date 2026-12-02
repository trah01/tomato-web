package fqapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/signer"
	"github.com/local/fanqieweb/internal/fqapi/web"
	"github.com/local/fanqieweb/internal/resilience"
)

const (
	aid             = "1967"
	versionCode     = "68132"
	updateVersionCd = "68132"
	appName         = "novelapp"
	devicePlatform  = "android"
	userAgentApp    = "com.dragon.read.oversea.gp/68132 (Linux; U; Android 12; zh_CN; ANA-AN00; Build/V417IR;tt-ok/3.12.13.4-tiktok)"

	baseAPI           = "https://api5-normal-sinfonlineb.fqnovel.com"
	snssdkRegisterURL = "https://log.snssdk.com/service/2/device_register/"
	alertCheckURL     = "https://ichannel.snssdk.com/service/2/app_alert_check/"
	registerURL       = "https://log5-applog.fqnovel.com/service/2/device_register/"
	keyURL            = "https://reading.snssdk.com/reading/crypt/registerkey"
)

// APIError 表示上游返回的错误。
type APIError struct {
	Status int
	Body   string
	Msg    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("fqapi: %s (status=%d body=%.200s)", e.Msg, e.Status, e.Body)
}

// Client 是番茄 API 客户端，整合签名器、设备池、内容接口与网页端公开接口。
type Client struct {
	http *http.Client
	web  *web.Client

	mu     sync.RWMutex
	signer signer.Signer
	device *Device
	key    string
	pool   *pool.DevicePool
}

// Options 用于配置 Client。
type Options struct {
	Timeout int // 秒
	Signer  signer.Signer
	Device  *Device
}

// New 创建客户端。
func New(opt Options) *Client {
	timeout := 20
	if opt.Timeout > 0 {
		timeout = opt.Timeout
	}
	sg := opt.Signer
	if sg == nil {
		sg = signer.NewPureSigner()
	}
	hc := &http.Client{Timeout: time.Duration(timeout) * time.Second}
	return &Client{
		http:   hc,
		signer: sg,
		web:    web.NewClient(hc),
		device: opt.Device,
	}
}

// Close 释放客户端后台资源（网页缓存刷新协程、设备池维护协程）。
func (c *Client) Close() {
	if c == nil {
		return
	}
	if c.web != nil {
		c.web.Close()
	}
	if p := c.poolRef(); p != nil {
		p.Close()
	}
}

// Web 返回网页端公开数据客户端（首页/榜单/目录/详情/搜索）。
func (c *Client) Web() *web.Client { return c.web }

// Signer 返回当前使用的签名器。
func (c *Client) Signer() signer.Signer {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.signer
}

// SetSigner 运行时热替换签名器（供前端切换纯算/unidbg 渠道使用）。
func (c *Client) SetSigner(sg signer.Signer) {
	if sg == nil {
		sg = signer.NewPureSigner()
	}
	c.mu.Lock()
	c.signer = sg
	c.mu.Unlock()
}

// UsePool 把设备池挂到客户端；传 nil 取消。
func (c *Client) UsePool(p *pool.DevicePool) {
	c.mu.Lock()
	c.pool = p
	c.mu.Unlock()
}

func (c *Client) poolRef() *pool.DevicePool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.pool
}

// NewDevicePool 创建一个绑定到当前 Client 的设备池。
func (c *Client) NewDevicePool(path string, size int, strategy pool.Strategy, logger func(string, ...any)) *pool.DevicePool {
	return pool.New(pool.Options{
		Path:     path,
		Size:     size,
		Strategy: strategy,
		Logger:   logger,
		Provision: func(ctx context.Context) (*pool.PoolSlot, error) {
			dev := randomDevice()
			if err := c.registerDevice(ctx, dev); err != nil {
				return nil, fmt.Errorf("设备注册失败: %w", err)
			}
			// 激活设备后再稍等片刻挂权益（对齐 tomato-supermarket 注册时序）。
			c.appAlertCheck(ctx, dev)
			_ = resilience.SleepContext(ctx, 1500*time.Millisecond)

			st := stateFromDevice(dev)
			slot := &pool.PoolSlot{
				Device:       st,
				DeviceType:   dev.Model,
				Health:       pool.SlotHealthy,
				RegisteredAt: time.Now().UnixMilli(),
			}
			if exp, err := c.ActivatePremium(ctx, st); err != nil {
				if logger != nil {
					logger("设备池: 设备 %s 权益激活跳过: %v", st.DeviceID, err)
				}
			} else if exp > 0 {
				slot.VIPExpireAt = exp
				if logger != nil {
					logger("设备池: 设备 %s 权益到期 %s", st.DeviceID, time.Unix(exp, 0).Format("2006-01-02"))
				}
			}
			return slot, nil
		},
		Activate: func(ctx context.Context, st *pool.DeviceState) (string, error) {
			dev := deviceFromState(st)
			if dev == nil {
				return "", errors.New("无效设备身份")
			}
			key, err := c.keyForDevice(ctx, dev)
			if err != nil {
				return "", fmt.Errorf("内容密钥申请失败: %w", err)
			}
			c.setDeviceAndKey(dev, key)
			return key, nil
		},
	})
}

// ---- 设备与密钥状态 ----

// Device 返回当前设备副本（可能为 nil）。
func (c *Client) Device() *Device {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.device == nil {
		return nil
	}
	cp := *c.device
	return &cp
}

// ContentKey 返回当前内容解密密钥（hex）。
func (c *Client) ContentKey() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.key
}

// SetKey 手动设置内容解密密钥（hex）。
func (c *Client) SetKey(hexKey string) {
	c.mu.Lock()
	c.key = hexKey
	c.mu.Unlock()
}

func (c *Client) setDeviceAndKey(dev *Device, hexKey string) {
	c.mu.Lock()
	c.device = dev
	c.key = hexKey
	c.mu.Unlock()
}

// SetCookie 设置网页会话 cookie。
func (c *Client) SetCookie(ck string) {
	if c.web != nil {
		c.web.SetCookie(ck)
	}
}

// Cookie 返回当前网页会话 cookie。
func (c *Client) Cookie() string {
	if c.web == nil {
		return ""
	}
	return c.web.Cookie()
}

// ExportDevice 导出当前设备身份，未注册时返回 nil。
func (c *Client) ExportDevice() *pool.DeviceState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.device == nil || c.device.DeviceID == "" {
		return nil
	}
	return stateFromDevice(c.device)
}

// LoadDevice 用已保存的身份替换当前设备，并清空内容密钥。
func (c *Client) LoadDevice(st *pool.DeviceState) {
	dev := deviceFromState(st)
	if dev == nil {
		return
	}
	c.setDeviceAndKey(dev, "")
}

// Register 生成随机设备并完成注册与激活，成功后缓存到 Client。
func (c *Client) Register(ctx context.Context) (*Device, error) {
	dev := randomDevice()
	if err := c.registerDevice(ctx, dev); err != nil {
		return nil, err
	}
	c.appAlertCheck(ctx, dev)
	c.setDeviceAndKey(dev, "")
	return dev, nil
}

// EnsureKey 注册设备并申请内容密钥（单设备模式或手动初始化用）。
func (c *Client) EnsureKey(ctx context.Context) error {
	if p := c.poolRef(); p != nil && !p.ActivatingNow() {
		_, err := p.Acquire(ctx)
		return err
	}
	if c.Device() != nil && c.ContentKey() != "" {
		return nil
	}
	if c.Device() == nil {
		if _, err := c.Register(ctx); err != nil {
			return err
		}
	}
	k, err := c.keyForDevice(ctx, c.Device())
	if err != nil {
		return err
	}
	c.SetKey(k)
	return nil
}

// ---- 批量取章（原子携带设备与密钥，杜绝轮换错配） ----

// BatchFullDecrypted 使用同一设备会话快照拉取并解密多章正文，命中风控自动切换重试。
func (c *Client) BatchFullDecrypted(ctx context.Context, itemIDs []string, bookID string) (map[string]string, error) {
	if bookID == "" {
		bookID = "0"
	}
	var out map[string]string
	err := c.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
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
			return &APIError{Status: http.StatusOK, Msg: "批量接口未返回可解密正文"}
		}
		out = decoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) batchFullOnce(ctx context.Context, sess *pool.Session, itemIDs []string, bookID string) (map[string]string, error) {
	dev := deviceFromState(&sess.Device)
	if dev == nil {
		return nil, errors.New("设备未注册")
	}
	q := url.Values{}
	q.Set("aid", aid)
	q.Set("app_name", appName)
	q.Set("channel", "0")
	q.Set("device_platform", devicePlatform)
	q.Set("device_id", dev.DeviceID)
	q.Set("device_type", "Honor10")
	q.Set("os_version", "0")
	q.Set("version_code", "66.9")
	q.Set("book_id", bookID)
	q.Set("item_ids", strings.Join(itemIDs, ","))
	q.Set("novel_text_type", "1")
	q.Set("req_type", "1")

	target := baseAPI + "/reading/reader/batch_full/v?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":      appReadUA,
		"Accept-Encoding": "gzip",
	}
	for k, v := range c.signForURL(ctx, target, q, "", nil) {
		hdr[k] = v
	}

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
		Code int `json:"code"`
		Data map[string]struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "响应解析失败"}
	}
	if jr.Code != 0 {
		return nil, &APIError{Status: status, Body: string(raw), Msg: fmt.Sprintf("业务错误 code=%d", jr.Code)}
	}
	out := make(map[string]string, len(jr.Data))
	for id, v := range jr.Data {
		out[id] = v.Content
	}
	return out, nil
}

// ---- 公共 HTTP / 签名辅助 ----

func (c *Client) signForURL(ctx context.Context, target string, q url.Values, cookie string, body []byte) map[string]string {
	return signer.SignURL(ctx, c.Signer(), target, q, cookie, body)
}

func (c *Client) signForURLWithGorgon(ctx context.Context, target string, q url.Values, cookie string, body []byte) map[string]string {
	return signer.SignURLWithOptions(ctx, c.Signer(), target, q, cookie, body, true)
}

func (c *Client) doRaw(ctx context.Context, method, target string, hdr map[string]string, body []byte) ([]byte, int, error) {
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	var reader io.Reader = resp.Body
	if resp.Header.Get("Content-Encoding") == "gzip" {
		if gz, gzErr := gzip.NewReader(resp.Body); gzErr == nil {
			defer gz.Close()
			reader = gz
		}
	}
	raw, readErr := io.ReadAll(reader)
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	return raw, resp.StatusCode, nil
}

func formatInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
