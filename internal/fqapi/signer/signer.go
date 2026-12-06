package signer

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"net/url"
	"strconv"
	"time"

	"github.com/local/fanqieweb/internal/fqsign"
)

// Signer 生成番茄 App 端请求签名头。
type Signer interface {
	Sign(query url.Values, cookie string) map[string]string
}

// BodySigner 由需要请求体参与签名的 Signer 实现。
type BodySigner interface {
	SignBody(q url.Values, body []byte) map[string]string
}

// URISigner 由需要完整请求 URL 的签名器实现。
type URISigner interface {
	SignURI(target string, q url.Values, cookie string, body []byte) map[string]string
}

// ContextURISigner 支持携带上下文超时/取消的完整 URL 签名接口。
type ContextURISigner interface {
	SignURIContext(ctx context.Context, target string, q url.Values, cookie string, body []byte) map[string]string
}

// RawQuerySigner 按原始查询串精确签名（避免 url.Values.Encode 重排参数顺序），可选附带 x-gorgon。
type RawQuerySigner interface {
	SignRawQuery(rawQuery string, body []byte, withGorgon bool) map[string]string
}

// HeaderSigner 按实际发出的完整 HTTP 请求头生成签名，避免远程签发头与真实请求头错配。
type HeaderSigner interface {
	SignRequest(ctx context.Context, target string, headers map[string]string, body []byte) map[string]string
}

// MD5Hex 返回小写十六进制 MD5，用于 x-ss-stub 请求头。
func MD5Hex(s string) string {
	return MD5HexBytes([]byte(s))
}

// MD5HexBytes 返回字节切片的小写十六进制 MD5。
func MD5HexBytes(b []byte) string {
	sum := md5.Sum(b) // pi-lens-ignore: go-weak-hash -- 上游协议规定用 MD5 作请求体摘要
	return hex.EncodeToString(sum[:])
}

// PureSigner 是本地纯算签名器：不依赖任何外部服务。
type PureSigner struct {
	AID       int64
	LicenseID int64
}

// NewPureSigner 创建纯算签名器（默认参数与番茄 App 一致）。
func NewPureSigner() *PureSigner {
	return &PureSigner{AID: 1967, LicenseID: 1611921764}
}

// Sign 实现 Signer：GET 请求（无请求体）。
func (p *PureSigner) Sign(q url.Values, cookie string) map[string]string {
	return p.signRaw(q.Encode(), nil, false)
}

// SignBody 实现 BodySigner：带请求体的 POST。
func (p *PureSigner) SignBody(q url.Values, body []byte) map[string]string {
	return p.signRaw(q.Encode(), body, false)
}

// SignRawQuery 实现 RawQuerySigner：严格按实际发出的 rawQuery 签名。
func (p *PureSigner) SignRawQuery(rawQuery string, body []byte, withGorgon bool) map[string]string {
	return p.signRaw(rawQuery, body, withGorgon)
}

func (p *PureSigner) aidFromQuery(rawQuery string) int64 {
	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			if v := q.Get("aid"); v != "" {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
					return n
				}
			}
		}
	}
	if p.AID > 0 {
		return p.AID
	}
	return 1967
}

func (p *PureSigner) signRaw(rawQuery string, body []byte, withGorgon bool) map[string]string {
	aid := p.aidFromQuery(rawQuery)
	lc := p.LicenseID
	if lc == 0 {
		lc = 1611921764
	}
	ts := time.Now().Unix()

	stub := ""
	if len(body) > 0 {
		sum := md5.Sum(body) // pi-lens-ignore: go-weak-hash -- 上游协议规定用 MD5 作请求体摘要
		stub = hex.EncodeToString(sum[:])
	}

	deviceID := ""
	installID := ""
	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			deviceID = q.Get("device_id")
			installID = q.Get("iid")
			if installID == "" {
				installID = q.Get("install_id")
			}
		}
	}

	out := map[string]string{
		"x-ss-req-ticket": strconv.FormatInt(ts*1000, 10),
		"x-khronos":       strconv.FormatInt(ts, 10),
		"x-gorgon":        fqsign.Gorgon(rawQuery, ts),
		"x-ladon":         fqsign.LadonEncrypt(ts, lc, aid, randomBytes(4)),
		"x-argus": fqsign.Argus(fqsign.ArgusOptions{
			QueryString: rawQuery,
			StubHex:     stub,
			Timestamp:   ts,
			AID:         aid,
			LicenseID:   lc,
			DeviceID:    deviceID,
			InstallID:   installID,
			RandField:   randomInt32(),
		}),
	}
	if stub != "" {
		out["x-ss-stub"] = stub
	}
	_ = withGorgon
	return out
}

// SignRequestWithHeaders 按实际发出的请求头签名：远程 unidbg 透传真实 UA/Cookie，纯算回退自动按原始查询串补齐四件套。
func SignRequestWithHeaders(ctx context.Context, sg Signer, target string, q url.Values, headers map[string]string, body []byte) map[string]string {
	if sg == nil {
		return nil
	}
	if hs, ok := sg.(HeaderSigner); ok {
		if h := hs.SignRequest(ctx, target, headers, body); len(h) > 0 {
			return h
		}
	}
	cookie := ""
	for k, v := range headers {
		if len(k) == 6 && (k == "Cookie" || k == "cookie") {
			cookie = v
			break
		}
	}
	return SignURLWithOptions(ctx, sg, target, q, cookie, body, true)
}

// SignURL 统一签名入口：优先按完整 URL 送远程签名，失败或纯算时精确按原始查询串签名。
func SignURL(ctx context.Context, sg Signer, target string, q url.Values, cookie string, body []byte) map[string]string {
	return SignURLWithOptions(ctx, sg, target, q, cookie, body, false)
}

// SignURLWithOptions 支持按原始查询串与可选 x-gorgon 进行签名。
func SignURLWithOptions(ctx context.Context, sg Signer, target string, q url.Values, cookie string, body []byte, withGorgon bool) map[string]string {
	if sg == nil {
		return nil
	}
	if f, ok := sg.(*FallbackSigner); ok {
		return f.SignURIWithOptions(ctx, target, q, cookie, body, withGorgon)
	}
	if cus, ok := sg.(ContextURISigner); ok {
		if h := cus.SignURIContext(ctx, target, q, cookie, body); len(h) > 0 {
			return h
		}
	}
	if us, ok := sg.(URISigner); ok {
		if h := us.SignURI(target, q, cookie, body); len(h) > 0 {
			return h
		}
	}
	if rqs, ok := sg.(RawQuerySigner); ok {
		rawQuery := ""
		if u, err := url.Parse(target); err == nil && u.RawQuery != "" {
			rawQuery = u.RawQuery
		} else if q != nil {
			rawQuery = q.Encode()
		}
		if h := rqs.SignRawQuery(rawQuery, body, withGorgon); len(h) > 0 {
			return h
		}
	}
	if len(body) > 0 {
		if bs, ok := sg.(BodySigner); ok {
			return bs.SignBody(q, body)
		}
	}
	return sg.Sign(q, cookie)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		for i := range b {
			b[i] = byte(i * 7 % 251)
		}
	}
	return b
}

func randomInt32() int32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return int32(time.Now().UnixNano() & 0x7fffffff)
	}
	return int32(binary.LittleEndian.Uint32(b[:]))
}
