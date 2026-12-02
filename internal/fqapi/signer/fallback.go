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

// SignURIContext 实现 ContextURISigner。
func (f *FallbackSigner) SignURIContext(ctx context.Context, target string, q url.Values, cookie string, body []byte) map[string]string {
	if f.Primary != nil {
		if h := SignURL(ctx, f.Primary, target, q, cookie, body); len(h) > 0 {
			return h
		}
	}
	return SignURL(ctx, f.Fallback, target, q, cookie, body)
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
