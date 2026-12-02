package fqapi

import (
	"crypto/md5"
	"encoding/hex"
	"net/url"
)

// Signer 生成番茄 App 端请求签名头。
//
// 本版本保留两条实现：本地纯算（PureSigner）与远程 unidbg 服务（RemoteSigner），
// 由 FallbackSigner 串联，远程可用时优先、失败时退回纯算。
// 签名输入与请求参数的对应关系随上游 App 版本变化，改动前先看 pure.go。
type Signer interface {
	Sign(query url.Values, cookie string) map[string]string
}

// URISigner 由需要完整请求 URL 的签名器实现。
//
// 远程 unidbg 服务按「host + path + query」整体签名，只给查询串不够；
// 本地纯算忽略 target 参数，仍按 query 计算。
type URISigner interface {
	SignURI(target string, q url.Values, cookie string, body []byte) map[string]string
}

// md5hex 返回小写十六进制 MD5，用于 x-ss-stub 请求头。
func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
