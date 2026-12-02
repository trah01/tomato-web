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

// MD5Hex 返回小写十六进制 MD5，用于 x-ss-stub 请求头。
func MD5Hex(s string) string {
	sum := md5.Sum([]byte(s)) // pi-lens-ignore: go-weak-hash -- 上游协议规定用 MD5 作请求体摘要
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
	return p.sign(q, nil)
}

// SignBody 实现 BodySigner：带请求体的 POST。
func (p *PureSigner) SignBody(q url.Values, body []byte) map[string]string {
	return p.sign(q, body)
}

func (p *PureSigner) sign(q url.Values, body []byte) map[string]string {
	aid := p.AID
	if aid == 0 {
		aid = 1967
	}
	lc := p.LicenseID
	if lc == 0 {
		lc = 1611921764
	}

	ts := time.Now().Unix()
	query := q.Encode()

	stub := ""
	if len(body) > 0 {
		sum := md5.Sum(body) // pi-lens-ignore: go-weak-hash -- 上游协议规定用 MD5 作请求体摘要
		stub = hex.EncodeToString(sum[:])
	}

	out := map[string]string{
		"x-ss-req-ticket": strconv.FormatInt(ts*1000, 10),
		"x-khronos":       strconv.FormatInt(ts, 10),
		"x-ladon":         fqsign.LadonEncrypt(ts, lc, aid, randomBytes(4)),
		"x-argus": fqsign.Argus(fqsign.ArgusOptions{
			QueryString: query,
			StubHex:     stub,
			Timestamp:   ts,
			AID:         aid,
			LicenseID:   lc,
			DeviceID:    q.Get("device_id"),
			RandField:   randomInt32(),
		}),
	}
	if stub != "" {
		out["x-ss-stub"] = stub
	}
	return out
}

// SignURL 统一签名入口：ContextURISigner → URISigner → BodySigner → Sign。
func SignURL(ctx context.Context, sg Signer, target string, q url.Values, cookie string, body []byte) map[string]string {
	if sg == nil {
		return nil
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
