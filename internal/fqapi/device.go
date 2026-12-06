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
	"github.com/local/fanqieweb/internal/fqapi/signer"
)

const (
	cnPkgName       = "com.dragon.read"
	cnChannel       = "xiaomi_1967_64"
	cnVersionCode   = "65132"
	cnVersionName   = "6.5.1.32"
	cnSDKVersion    = "v04.04.05-ov-android"
	cnTTNetFragment = "TTNetVersion:9ac8d95c 2024-11-25 QuicVersion:3f326df4 2024-11-14"
)

// Device 保存运行期设备注册结果。
type Device struct {
	DeviceID   string `json:"device_id"`
	InstallID  string `json:"install_id"`
	CDID       string `json:"cdid"`
	Brand      string `json:"brand"`
	Model      string `json:"model"`
	OSVersion  string `json:"os_version"`
	DPI        string `json:"dpi"`
	Resolution string `json:"resolution"`

	spec *deviceSpec
}

// Cookie 拼装 install_id cookie；未分配 install_id 时返回空串。
func (d *Device) Cookie() string {
	if d == nil || d.InstallID == "" {
		return ""
	}
	return "store-region=cn-zj; store-region-src=did; install_id=" + d.InstallID
}

// AppUA 返回与当前设备机型、系统版本及国内版包名一致的客户端 User-Agent。
func (d *Device) AppUA() string {
	osVer, model := "12", "MI 12"
	if d != nil {
		osVer = firstNonEmpty(d.OSVersion, osVer)
		model = firstNonEmpty(d.Model, model)
	}
	return fmt.Sprintf("%s/%s (Linux; U; Android %s; zh_CN; %s; Build/V417IR;tt-ok/3.12.13.4-tiktok)",
		cnPkgName, cnVersionCode, osVer, model)
}

// ReaderQuery 构造与注册设备指纹严格一致的阅读/书城接口查询参数。
func (d *Device) ReaderQuery(extra map[string]string) url.Values {
	nowMs := time.Now().UnixMilli()
	brand, model, osVer, dpi, res := "Xiaomi", "MI 12", "12", "480", "2400*1080"
	did, iid, cdid := "", "", ""
	if d != nil {
		brand = firstNonEmpty(d.Brand, brand)
		model = firstNonEmpty(d.Model, model)
		osVer = firstNonEmpty(d.OSVersion, osVer)
		dpi = firstNonEmpty(d.DPI, dpi)
		res = firstNonEmpty(d.Resolution, res)
		did = d.DeviceID
		iid = d.InstallID
		cdid = d.CDID
	}
	osAPI := "32"
	switch osVer {
	case "10":
		osAPI = "29"
	case "13":
		osAPI = "33"
	}
	q := url.Values{
		"aid": {aid}, "app_name": {appName}, "channel": {cnChannel}, "device_platform": {devicePlatform},
		"os": {"android"}, "ssmix": {"a"}, "ac": {"wifi"}, "language": {"zh"}, "host_abi": {"arm64-v8a"},
		"dragon_device_type": {"phone"}, "compliance_status": {"0"}, "need_personal_recommend": {"1"},
		"player_so_load": {"1"}, "is_android_pad_screen": {"0"}, "version_code": {cnVersionCode},
		"version_name": {cnVersionName}, "manifest_version_code": {cnVersionCode},
		"update_version_code": {cnVersionCode}, "pv_player": {cnVersionCode},
		"device_brand": {brand}, "device_type": {model}, "os_version": {osVer}, "os_api": {osAPI},
		"dpi": {dpi}, "resolution": {res}, "_rticket": {formatInt64(nowMs)}, "ts": {formatInt64(nowMs / 1000)},
	}
	if did != "" {
		q.Set("device_id", did)
	}
	if iid != "" {
		q.Set("iid", iid)
	}
	if cdid != "" {
		q.Set("cdid", cdid)
	}
	for k, v := range extra {
		q.Set(k, v)
	}
	return q
}

// ReaderHeaders 构造与设备身份匹配的 App 阅读请求头。
func (d *Device) ReaderHeaders() map[string]string {
	nowMs := time.Now().UnixMilli()
	hdr := map[string]string{
		"User-Agent":                d.AppUA(),
		"Accept":                    "application/json; charset=utf-8,application/x-protobuf",
		"Accept-Encoding":           "gzip",
		"x-xs-from-web":             "0",
		"x-ss-req-ticket":           formatInt64(nowMs),
		"x-vc-bdturing-sdk-version": "3.7.4.cn",
		"lc":                        "101",
		"sdk-version":               "2",
		"x-tt-store-region":         "cn-zj",
		"x-tt-store-region-src":     "did",
	}
	if ck := d.Cookie(); ck != "" {
		hdr["Cookie"] = ck
	}
	return hdr
}

func (d *Device) openUDID() string {
	if d.spec != nil && d.spec.OpenUDID != "" {
		return d.spec.OpenUDID
	}
	if d.DeviceID != "" {
		return d.DeviceID
	}
	return codec.RandHex(16)
}

func (d *Device) cronetUA() string {
	return fmt.Sprintf("com.dragon.read/%s (Linux; U; Android %s; zh_CN; %s; Build/MMB29M; Cronet/%s)",
		cnVersionCode, firstNonEmpty(d.OSVersion, "10"), firstNonEmpty(d.Model, "MI 12"), cnTTNetFragment)
}

func stateFromDevice(d *Device) *pool.DeviceState {
	if d == nil {
		return nil
	}
	return &pool.DeviceState{
		DeviceID: d.DeviceID, InstallID: d.InstallID, CDID: d.CDID,
		Brand: d.Brand, Model: d.Model, OSVersion: d.OSVersion, DPI: d.DPI, Resolution: d.Resolution,
	}
}

func deviceFromState(st *pool.DeviceState) *Device {
	if st == nil || st.DeviceID == "" {
		return nil
	}
	return &Device{
		DeviceID: st.DeviceID, InstallID: st.InstallID, CDID: st.CDID,
		Brand: st.Brand, Model: st.Model, OSVersion: st.OSVersion, DPI: st.DPI, Resolution: st.Resolution,
	}
}

type deviceSpec struct {
	DeviceID, InstallID, CDID, ClientUDID, OpenUDID, SigHash string
	Brand, Model, OSVersion, Release                         string
	DPI, Density, Resolution, ROM, ROMVersion, CPUABI        string
	IPv6, ReqID                                              string
	OSAPI                                                    int
	InstallTime                                              int64
}

var brands = []struct {
	name   string
	models []string
}{
	{"Xiaomi", []string{"MI 12", "24031PN0DC", "2304FPN6DC", "23078RKD5C"}},
	{"HUAWEI", []string{"ELS-AN00", "TAS-AL00", "ANA-AN00", "NOH-AN00"}},
	{"OPPO", []string{"CPH2207", "CPH2371", "PEDM00"}},
	{"vivo", []string{"V2197A", "V2073A", "V2055A"}},
	{"OnePlus", []string{"LE2100", "LE2110", "IN2010"}},
}

var androidVersions = []struct {
	ver     string
	api     int
	release string
}{
	{"10", 29, "MMB29M"},
	{"12", 32, "V417IR"},
	{"13", 33, "V433IR"},
}

var resolutions = []struct{ res, dpi, density string }{
	{"1440*2392", "560", "xxhdpi"},
	{"2400*1080", "480", "xxhdpi"},
	{"2340*1080", "440", "xxhdpi"},
	{"1920*1080", "480", "xxhdpi"},
}

func randomDevice() *Device {
	b := brands[codec.RandInt(len(brands))]
	model := b.models[codec.RandInt(len(b.models))]
	av := androidVersions[codec.RandInt(len(androidVersions))]
	rs := resolutions[codec.RandInt(len(resolutions))]

	spec := &deviceSpec{
		DeviceID: codec.RandDigits(16), InstallID: codec.RandDigits(16),
		CDID: codec.RandUUID(), ClientUDID: codec.RandUUID(), OpenUDID: codec.RandHex(16),
		SigHash: signer.MD5Hex(codec.RandUUID()), Brand: b.name, Model: model,
		OSVersion: av.ver, OSAPI: av.api, Release: av.release,
		DPI: rs.dpi, Density: rs.density, Resolution: rs.res,
		ROM: "EMUI-" + codec.RandAlnum(13), ROMVersion: codec.RandAlnum(2),
		CPUABI: "arm64-v8a", IPv6: codec.RandIPv6(), ReqID: codec.RandUUID(),
		InstallTime: time.Now().UnixMilli() - codec.RandInt64(86400000, 31536000000),
	}
	return &Device{
		DeviceID: spec.DeviceID, InstallID: spec.InstallID, CDID: spec.CDID,
		Brand: spec.Brand, Model: spec.Model, OSVersion: spec.OSVersion,
		DPI: spec.DPI, Resolution: spec.Resolution, spec: spec,
	}
}

func (d *Device) ensureSpec(genTime int64) *deviceSpec {
	if d.spec != nil {
		return d.spec
	}
	return &deviceSpec{
		Brand: firstNonEmpty(d.Brand, "Xiaomi"), Model: firstNonEmpty(d.Model, "MI 12"),
		OSVersion: firstNonEmpty(d.OSVersion, "10"), OSAPI: 29, Release: "MMB29M",
		DPI: firstNonEmpty(d.DPI, "560"), Density: "mdpi", Resolution: firstNonEmpty(d.Resolution, "1440*2392"),
		ROM: "EMUI-" + codec.RandAlnum(13), ROMVersion: codec.RandAlnum(2), CPUABI: "arm64-v8a",
		CDID: firstNonEmpty(d.CDID, codec.RandUUID()), OpenUDID: codec.RandHex(16), ClientUDID: codec.RandUUID(),
		SigHash: signer.MD5Hex(codec.RandUUID()), IPv6: codec.RandIPv6(), ReqID: codec.RandUUID(),
		InstallTime: genTime - 86400000,
	}
}

func (d *Device) snssdkURLParams(extra map[string]string) url.Values {
	s := d.ensureSpec(time.Now().UnixMilli())
	q := url.Values{
		"tt_data": {"a"}, "os_api": {strconv.Itoa(s.OSAPI)}, "device_type": {s.Model},
		"ssmix": {"a"}, "manifest_version_code": {cnVersionCode}, "dpi": {s.DPI},
		"version_name": {cnVersionName}, "ts": {formatInt64(time.Now().Unix())},
		"cpu_support64": {"true"}, "app_type": {"normal"}, "appTheme": {"light"},
		"ac": {"wifi"}, "host_abi": {"arm64-v8a"}, "update_version_code": {cnVersionCode},
		"channel": {cnChannel}, "_rticket": {formatInt64(time.Now().UnixMilli())},
		"device_platform": {"android"}, "version_code": {cnVersionCode}, "cdid": {s.CDID},
		"os": {"android"}, "is_android_pad": {"0"}, "openudid": {s.OpenUDID},
		"package": {cnPkgName}, "resolution": {s.Resolution}, "os_version": {s.OSVersion},
		"language": {"zh"}, "device_brand": {s.Brand}, "aid": {aid},
		"app_name": {"novel"}, "mcc_mnc": {"46007"},
	}
	for k, v := range extra {
		q.Set(k, v)
	}
	return q
}

func (d *Device) snssdkHeader(genTime int64) map[string]any {
	s := d.ensureSpec(genTime)
	return map[string]any{
		"display_name": "番茄小说", "update_version_code": cnVersionCode,
		"manifest_version_code": cnVersionCode, "aid": 1967, "channel": cnChannel,
		"package": cnPkgName, "app_version": cnVersionName, "version_code": cnVersionCode,
		"sdk_version": cnSDKVersion, "sdk_target_version": 29, "os": "Android",
		"os_version": s.OSVersion, "os_api": strconv.Itoa(s.OSAPI),
		"device_model": s.Model, "device_brand": s.Brand, "device_manufacturer": "Google",
		"device_category": "phone", "cpu_abi": s.CPUABI, "release_build": codec.RandUUID(),
		"density_dpi": s.DPI, "display_density": "mdpi",
		"resolution": strings.ReplaceAll(s.Resolution, "*", "x"),
		"language": "zh", "mac": codec.RandMAC(), "timezone": 8, "access": "wifi",
		"not_request_sender": 0, "carrier": "CHINA MOBILE", "mcc_mnc": "46007",
		"rom": s.ROM, "rom_version": s.ROMVersion, "sig_hash": s.SigHash,
		"openudid": s.OpenUDID, "clientudid": s.ClientUDID, "sim_serial_number": []any{},
		"region": "CN", "tz_name": "Asia/Shanghai", "tz_offset": 28800, "sim_region": "cn",
	}
}

type registerResp struct {
	DeviceID     json.Number `json:"device_id"`
	DeviceIDStr  string      `json:"device_id_str"`
	InstallID    json.Number `json:"install_id"`
	InstallIDStr string      `json:"install_id_str"`
}

// registerDevice 优先走国内版 log.snssdk.com（gzip + tt_encrypt），失败时回退旧注册端点。
func (c *Client) registerDevice(ctx context.Context, dev *Device) error {
	if dev == nil {
		return errors.New("设备信息为空")
	}
	if err := c.registerDeviceSNSSDK(ctx, dev); err == nil {
		return nil
	}
	return c.registerDeviceLegacy(ctx, dev)
}

func (c *Client) registerDeviceSNSSDK(ctx context.Context, dev *Device) error {
	now := time.Now().UnixMilli()
	jsonData, err := json.Marshal(map[string]any{
		"magic_tag": "ss_app_log",
		"header":    dev.snssdkHeader(now),
		"_gen_time": now,
	})
	if err != nil {
		return err
	}
	gz, err := codec.GzipBytes(jsonData)
	if err != nil {
		return err
	}
	postData, err := codec.TTEncrypt(gz)
	if err != nil {
		return err
	}

	q := dev.snssdkURLParams(nil)
	target := snssdkRegisterURL + "?" + q.Encode()
	hdr := map[string]string{
		"Content-Type":    "application/octet-stream;tt-data=a",
		"Accept-Encoding": "gzip",
		"User-Agent":      dev.cronetUA(),
	}

	raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, postData)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return &APIError{Status: status, Body: string(raw), Msg: "snssdk 设备注册失败"}
	}
	return parseRegisterResp(raw, status, dev)
}

func (c *Client) registerDeviceLegacy(ctx context.Context, dev *Device) error {
	now := time.Now().UnixMilli()
	body, err := json.Marshal(map[string]any{
		"magic_tag": "ss_app_log",
		"header":    dev.snssdkHeader(now),
		"_gen_time": now,
	})
	if err != nil {
		return err
	}
	q := url.Values{
		"aid": {aid}, "version_code": {versionCode}, "channel": {"googleplay"},
		"package": {"com.dragon.read.oversea.gp"}, "_rticket": {formatInt64(now)},
		"use_store_region_cookie": {"1"}, "okhttp_version": {"4.2.137.76-fanqie"},
	}

	target := registerURL + "?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":                userAgentApp,
		"Accept":                    "application/json",
		"Content-Type":              "application/json",
		"x-ss-req-ticket":           formatInt64(now),
		"x-ss-stub":                 strings.ToUpper(signer.MD5Hex(string(body))),
		"x-vc-bdturing-sdk-version": "3.7.2.cn",
		"Cookie":                    dev.Cookie(),
	}
	for k, v := range c.signForURL(ctx, target, q, dev.Cookie(), body) {
		hdr[k] = v
	}

	raw, status, err := c.doRaw(ctx, http.MethodPost, target, hdr, body)
	if err != nil {
		return err
	}
	return parseRegisterResp(raw, status, dev)
}

func parseRegisterResp(raw []byte, status int, dev *Device) error {
	var rr registerResp
	if err := json.Unmarshal(raw, &rr); err != nil {
		return &APIError{Status: status, Body: string(raw), Msg: "设备注册响应不是合法 JSON"}
	}
	did := firstNonEmpty(rr.DeviceIDStr, rr.DeviceID.String())
	iid := firstNonEmpty(rr.InstallIDStr, rr.InstallID.String())
	if did == "" || did == "0" {
		return &APIError{Status: status, Body: string(raw), Msg: "设备注册未返回有效 device_id"}
	}
	dev.DeviceID = did
	dev.InstallID = iid
	return nil
}

// appAlertCheck 对齐 tomato-supermarket 的设备激活步骤（尽力而为，不阻断主流程）。
func (c *Client) appAlertCheck(ctx context.Context, dev *Device) {
	if dev == nil || dev.DeviceID == "" {
		return
	}
	q := dev.snssdkURLParams(map[string]string{
		"device_id": dev.DeviceID,
		"iid":       dev.InstallID,
	})
	target := alertCheckURL + "?" + q.Encode()
	hdr := map[string]string{
		"Content-Type":              "application/octet-stream;tt-data=a",
		"Accept-Encoding":           "gzip",
		"log-encode-type":           "gzip",
		"x-tt-request-tag":          "t=0;n=1",
		"x-ss-req-ticket":           formatInt64(time.Now().UnixMilli()),
		"sdk-version":               "2",
		"passport-sdk-version":      cnVersionCode,
		"x-vc-bdturing-sdk-version": "3.7.4.cn",
		"User-Agent":                dev.cronetUA(),
	}
	for k, v := range c.signForURLWithGorgon(ctx, target, q, "", nil) {
		hdr[k] = v
	}
	_, _, _ = c.doRaw(ctx, http.MethodGet, target, hdr, nil)
}
