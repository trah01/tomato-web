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

	"github.com/local/fanqieweb/internal/fqapi/codec"
	"github.com/local/fanqieweb/internal/fqapi/pool"
)

const (
	fullMgetURL = "https://novelfm-hl.snssdk.com/novelfm/playerapi/full/mget/v1/"

	privilegeVersionCode = "61532"
	privilegeVersionName = "6.1.5.32"
	privilegeID          = "7210376203117531962"
	privilegeAmount      = 2592000
)

var privilegeAddURL = "https://api5-normal-sinfonlinea.fqnovel.com/reading/user/privilege/add/v/"

// DecryptChapter 解密章节正文（导出转发，兼容既有调用方）。
func DecryptChapter(encB64, keyHex string) (string, error) {
	return codec.DecryptChapter(encB64, keyHex)
}

// FetchContentFullMget 通过 novelfm/playerapi/full/mget/v1（CM DH 握手 + AES-256）取章，
// 不依赖 registerkey，作为纯算通道的强保底。
func (c *Client) FetchContentFullMget(ctx context.Context, bookID string, itemIDs []string) (map[string]string, error) {
	if bookID == "" || len(itemIDs) == 0 {
		return nil, errors.New("full/mget 缺少 bookId 或 itemIds")
	}
	var out map[string]string
	err := c.withDeviceSession(ctx, 2, func(sess *pool.Session) error {
		m, err := c.fetchFullMgetOnce(ctx, sess, bookID, itemIDs)
		if err == nil {
			out = m
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) fetchFullMgetOnce(ctx context.Context, sess *pool.Session, bookID string, itemIDs []string) (map[string]string, error) {
	dev := deviceFromState(&sess.Device)
	if dev == nil {
		return nil, errors.New("设备未注册")
	}
	cm, err := codec.NewCMHandshake()
	if err != nil {
		return nil, err
	}
	clientKey, err := cm.ClientKey()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"book_id":  bookID,
		"item_ids": itemIDs,
		"key":      clientKey,
	})
	if err != nil {
		return nil, err
	}

	q := url.Values{
		"aid": {"3040"}, "app_name": {appName}, "channel": {cnChannel},
		"device_id": {dev.DeviceID}, "device_platform": {devicePlatform},
		"device_type": {firstNonEmpty(dev.Model, "MI 12")}, "device_brand": {firstNonEmpty(dev.Brand, "Xiaomi")},
		"iid": {dev.InstallID}, "os_version": {firstNonEmpty(dev.OSVersion, "12")},
		"version_code": {"58932"}, "version_name": {"5.8.9.32"},
		"_rticket": {formatInt64(time.Now().UnixMilli())},
	}

	target := fullMgetURL + "?" + q.Encode()
	hdr := dev.ReaderHeaders()
	hdr["Content-Type"] = "application/json; charset=utf-8"
	c.signRequest(ctx, target, q, hdr, body)

	raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, body)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "full/mget 接口返回错误"}
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "full/mget 返回空响应"}
	}

	var root struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			ItemInfos json.RawMessage `json:"item_infos"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "full/mget 响应解析失败"}
	}
	if root.Code != 0 {
		return nil, &APIError{
			Status: status,
			Code:   root.Code,
			Body:   string(raw),
			Msg:    fmt.Sprintf("full/mget 业务错误 code=%d %s", root.Code, root.Message),
		}
	}

	type mgetItem struct {
		ItemID  codec.FlexString `json:"item_id"`
		Key     string           `json:"key"`
		Content string           `json:"content"`
	}
	out := make(map[string]string)
	var byMap map[string]mgetItem
	if err := json.Unmarshal(root.Data.ItemInfos, &byMap); err == nil {
		for id, item := range byMap {
			if plain, derr := cm.Decrypt(item.Key, item.Content); derr == nil && strings.TrimSpace(plain) != "" {
				out[id] = plain
			}
		}
	} else {
		var byArr []mgetItem
		if err := json.Unmarshal(root.Data.ItemInfos, &byArr); err == nil {
			for _, item := range byArr {
				id := string(item.ItemID)
				if id == "" {
					continue
				}
				if plain, derr := cm.Decrypt(item.Key, item.Content); derr == nil && strings.TrimSpace(plain) != "" {
					out[id] = plain
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, &APIError{Status: status, Body: "", Msg: "full/mget 未返回可解密正文"}
	}
	return out, nil
}

// ActivatePremium 给指定设备挂 30 天阅读权益（可选步骤，失败可忽略）。
func (c *Client) ActivatePremium(ctx context.Context, st *pool.DeviceState) (int64, error) {
	dev := deviceFromState(st)
	if dev == nil {
		return 0, fmt.Errorf("设备未注册")
	}
	q := dev.ReaderQuery(map[string]string{
		"version_code":          privilegeVersionCode,
		"version_name":          privilegeVersionName,
		"manifest_version_code": privilegeVersionCode,
		"update_version_code":   privilegeVersionCode,
	})

	payload := fmt.Sprintf(
		`{"add_count_daily":0,"amount":%d,"privilege_id":%s,"from":8,"unique_key":"%d"}`,
		privilegeAmount, privilegeID, time.Now().UnixMilli(),
	)

	target := privilegeAddURL + "?" + q.Encode()
	hdr := dev.ReaderHeaders()
	hdr["Content-Type"] = "application/json; charset=utf-8"
	c.signRequest(ctx, target, q, hdr, []byte(payload))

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
