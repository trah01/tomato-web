package signer

import (
	"context"
	"net/url"

	"github.com/local/fanqieweb/internal/resilience"
)

// FallbackSigner 串联主签名器（远程 unidbg）与保底签名器（本地纯算）。
//
// Primary 不可用、熔断或返回空签名时无缝退回 Fallback；
// Primary 熔断冷却结束后自动探测恢复，无需重启服务。
type FallbackSigner struct {
	Primary  Signer
	Fallback Signer
}

// Sign 实现 Signer。
func (f *FallbackSigner) Sign(q url.Values, cookie string) map[string]string {
	if f.Primary != nil {
		if h := f.Primary.Sign(q, cookie); len(h) > 0 {
			return h
		}
	}
	return f.Fallback.Sign(q, cookie)
}

// SignBody 实现 BodySigner。
func (f *FallbackSigner) SignBody(q url.Values, body []byte) map[string]string {
	if f.Primary != nil {
		if bs, ok := f.Primary.(BodySigner); ok {
			if h := bs.SignBody(q, body); len(h) > 0 {
				return h
			}
		}
	}
	if bs, ok := f.Fallback.(BodySigner); ok {
		return bs.SignBody(q, body)
	}
	return f.Fallback.Sign(q, "")
}

// SignURI 实现 URISigner。
func (f *FallbackSigner) SignURI(target string, q url.Values, cookie string, body []byte) map[string]string {
	return f.SignURIContext(context.Background(), target, q, cookie, body)
}

// SignURIWithOptions 支持在主签名器不可用时向保底签名器透传 withGorgon。
func (f *FallbackSigner) SignURIWithOptions(ctx context.Context, target string, q url.Values, cookie string, body []byte, withGorgon bool) map[string]string {
	if f.Primary != nil {
		if h := SignURLWithOptions(ctx, f.Primary, target, q, cookie, body, withGorgon); len(h) > 0 {
			return h
		}
	}
	if f.Fallback == nil {
		return nil
	}
	return SignURLWithOptions(ctx, f.Fallback, target, q, cookie, body, withGorgon)
}

// SignURIContext 实现 ContextURISigner。
func (f *FallbackSigner) SignURIContext(ctx context.Context, target string, q url.Values, cookie string, body []byte) map[string]string {
	return f.SignURIWithOptions(ctx, target, q, cookie, body, false)
}

// SignRequest 实现 HeaderSigner：优先透传完整请求头送远程签名，失败时自动退回本地纯算。
func (f *FallbackSigner) SignRequest(ctx context.Context, target string, headers map[string]string, body []byte) map[string]string {
	if f.Primary != nil {
		if hs, ok := f.Primary.(HeaderSigner); ok {
			if h := hs.SignRequest(ctx, target, headers, body); len(h) > 0 {
				return h
			}
		} else if h := SignURLWithOptions(ctx, f.Primary, target, nil, headers["Cookie"], body, true); len(h) > 0 {
			return h
		}
	}
	if f.Fallback == nil {
		return nil
	}
	if hs, ok := f.Fallback.(HeaderSigner); ok {
		if h := hs.SignRequest(ctx, target, headers, body); len(h) > 0 {
			return h
		}
	}
	return SignURLWithOptions(ctx, f.Fallback, target, nil, headers["Cookie"], body, true)
}

// SignRawQuery 实现 RawQuerySigner：优先远程签名，否则由 Fallback 按原始查询串签名（支持 withGorgon）。
func (f *FallbackSigner) SignRawQuery(rawQuery string, body []byte, withGorgon bool) map[string]string {
	if f.Fallback == nil {
		return nil
	}
	if rqs, ok := f.Fallback.(RawQuerySigner); ok {
		return rqs.SignRawQuery(rawQuery, body, withGorgon)
	}
	q, _ := url.ParseQuery(rawQuery)
	if len(body) > 0 {
		if bs, ok := f.Fallback.(BodySigner); ok {
			return bs.SignBody(q, body)
		}
	}
	return f.Fallback.Sign(q, "")
}

// PrimaryAvailable 返回主签名器当前是否未熔断。
func (f *FallbackSigner) PrimaryAvailable() bool {
	if rs, ok := f.Primary.(*RemoteSigner); ok {
		return rs.Available()
	}
	return f.Primary != nil
}

// PrimaryBreakerSnapshot 返回主签名器的熔断快照（未配置远程签名器时为 nil）。
func (f *FallbackSigner) PrimaryBreakerSnapshot() *resilience.BreakerSnapshot {
	if rs, ok := f.Primary.(*RemoteSigner); ok && rs.Breaker() != nil {
		snap := rs.Breaker().Snapshot()
		return &snap
	}
	return nil
}
