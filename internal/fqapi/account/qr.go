package account

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// QRCode 扫码登录票据。
type QRCode struct {
	Token  string `json:"token"`
	Image  string `json:"image"`
	Text   string `json:"text"`
	Expire int64  `json:"expireAt"`
}

// QRStatus 扫码轮询结果。
type QRStatus struct {
	State      string `json:"state"` // waiting | scanned | confirmed
	Message    string `json:"message"`
	Redirected string `json:"-"`
}

func passportQuery() url.Values {
	q := url.Values{}
	q.Set("aid", passportAID)
	q.Set("app_name", "novelapp")
	q.Set("version_code", "57700")
	q.Set("device_platform", "web")
	q.Set("channel", "novel")
	q.Set("sdk_version", "1.6.1")
	q.Set("passport_sdk_version", "2.0.0")
	q.Set("new_user", "0")
	return q
}

// LoginWithCookie 用浏览器复制的 Cookie 建立会话。
func (a *Account) LoginWithCookie(ctx context.Context, raw string) (*UserInfo, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "sessionid") {
		return nil, fmt.Errorf("Cookie 中缺少 sessionid，请复制完整的一行")
	}
	a.setCookieHeader(raw)

	u, err := a.fetchUserInfo(ctx)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, fmt.Errorf("Cookie 已失效或不属于有效账号")
	}
	a.mu.Lock()
	a.user = u
	a.mu.Unlock()
	if err := a.Save(); err != nil {
		a.setErr("会话已建立但保存失败: " + err.Error())
	}
	return u, nil
}

// StartQRLogin 获取登录二维码。
func (a *Account) StartQRLogin(ctx context.Context) (*QRCode, error) {
	q := passportQuery()
	q.Set("next", passportNext)
	u := baseWeb + "/passport/web/get_qrcode/?" + q.Encode()

	raw, status, err := a.get(ctx, u)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "获取二维码失败：服务端返回空响应"}
	}

	var jr struct {
		Data struct {
			Token       string      `json:"token"`
			QRToken     string      `json:"qr_token"`
			QRCode      string      `json:"qrcode"`
			QRCodeURL   string      `json:"qrcode_index_url"`
			ExpireTime  json.Number `json:"expire_time"`
			ErrorCode   json.Number `json:"error_code"`
			Description string      `json:"description"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "二维码响应解析失败"}
	}
	d := jr.Data
	if code := d.ErrorCode.String(); code != "" && code != "0" {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "获取二维码失败：" + firstNonEmpty(d.Description, "错误码 "+code)}
	}
	token := firstNonEmpty(d.Token, d.QRToken)
	if token == "" {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "获取二维码失败：缺少 token"}
	}

	img := d.QRCodeURL
	if d.QRCode != "" {
		img = "data:image/png;base64," + d.QRCode
	}
	exp, _ := d.ExpireTime.Int64()
	return &QRCode{Token: token, Image: img, Text: d.QRCodeURL, Expire: exp}, nil
}

// PollQRLogin 查询一次扫码状态。
func (a *Account) PollQRLogin(ctx context.Context, token string) (*QRStatus, error) {
	q := passportQuery()
	q.Set("next", passportNext)
	q.Set("token", token)
	u := baseWeb + "/passport/web/check_qrconnect/?" + q.Encode()

	raw, _, err := a.get(ctx, u)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return &QRStatus{State: "waiting", Message: "等待扫码…"}, nil
	}

	var jr struct {
		Data struct {
			Status      string      `json:"status"`
			RedirectURL string      `json:"redirect_url"`
			ErrorCode   json.Number `json:"error_code"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return &QRStatus{State: "waiting", Message: "等待扫码…"}, nil
	}
	st := strings.ToLower(jr.Data.Status)
	redirect := jr.Data.RedirectURL

	if redirect != "" || matchesAny(st, "confirm", "success", "done", "ok", "accept") {
		return &QRStatus{State: "confirmed", Message: "已确认，正在完成登录…", Redirected: redirect}, nil
	}
	if matchesAny(st, "scan") {
		return &QRStatus{State: "scanned", Message: "已扫码，请在手机上点击「确认登录」"}, nil
	}
	return &QRStatus{State: "waiting", Message: "等待扫码…"}, nil
}

// FinishQRLogin 跟随跳转建立会话并校验登录态。
func (a *Account) FinishQRLogin(ctx context.Context, redirect string) (*UserInfo, error) {
	targets := []string{}
	if redirect != "" {
		targets = append(targets, redirect)
	}
	if redirect != passportNext {
		targets = append(targets, passportNext)
	}

	var lastErr error
	for _, t := range targets {
		if t == "" {
			continue
		}
		if _, _, err := a.get(ctx, t); err != nil {
			lastErr = err
			continue
		}
		if u, err := a.fetchUserInfo(ctx); err == nil && u != nil {
			a.mu.Lock()
			a.user = u
			a.mu.Unlock()
			if err := a.Save(); err != nil {
				a.setErr("会话已建立但保存失败: " + err.Error())
			}
			return u, nil
		}
	}
	if u, err := a.fetchUserInfo(ctx); err == nil && u != nil {
		a.mu.Lock()
		a.user = u
		a.mu.Unlock()
		_ = a.Save()
		return u, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("扫码已确认，但未能建立会话")
	}
	a.setErr(lastErr.Error())
	return nil, lastErr
}

func matchesAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
