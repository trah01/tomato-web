package codec

import (
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
)

const (
	ttFixedStringB64 = "TdTC5rgxYgkOUrPHpnM7pByyRiuCmrWKGWs521cXdST0m69/COjWjSanLjfBqVovHwWlGJKu8pSXMrYqOKrdWA=="
	cmPrimeHex       = "ffffffffffffffffc90fdaa22168c234c4c6628b80dc1cd129024e088a67cc74020bbea63b139b22514a08798e3404ddef9519b3cd3a431b302b0a6df25f14374fe1356d6d51c245e485b576625e7ec6f44c42e9a637ed6b0bff5cb6f406b7edee386bfb5a899fa5ae9f24117c4b1fe649286651ece45b3dc2007cb8a163bf0598da48361c55d39a69163fa8fd24cf5f83655d23dca3ad961c62f356208552bb9ed529077096966d670c354e4abc9804f1746c08ca237327ffffffffffffffff"
)

var (
	// TTMagic 是 tt-data=a 加密载荷的固定 6 字节头部。
	TTMagic     = []byte{0x74, 0x63, 0x05, 0x10, 0x00, 0x00}
	cmPrimeOnce sync.Once
	cmPrimeVal  *big.Int
)

// CMPrime 返回 3072-bit MODP（RFC 3526 Group 15）素数。
func CMPrime() *big.Int {
	cmPrimeOnce.Do(func() {
		cmPrimeVal, _ = new(big.Int).SetString(cmPrimeHex, 16)
	})
	return cmPrimeVal
}

// TTEncrypt 实现字节系 device_register 的 tt-data=a 请求体加密。
func TTEncrypt(data []byte) ([]byte, error) {
	fixed, err := base64.StdEncoding.DecodeString(ttFixedStringB64)
	if err != nil {
		return nil, err
	}
	r32 := RandBytes(32)
	inner := sha512.Sum512(r32)

	h := sha512.New()
	h.Write(inner[:])
	h.Write(fixed)
	hv := h.Sum(nil)

	dataHash := sha512.Sum512(data)
	plain := make([]byte, 0, len(dataHash)+len(data))
	plain = append(plain, dataHash[:]...)
	plain = append(plain, data...)

	ct, err := aesCBCEncryptRaw(plain, hv[:16], hv[16:32])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(TTMagic)+len(r32)+len(ct))
	out = append(out, TTMagic...)
	out = append(out, r32...)
	out = append(out, ct...)
	return out, nil
}

// CMHandshake 实现 novelfm/playerapi/full/mget/v1 使用的 3072-bit DH 握手与 AES-256 解密。
type CMHandshake struct {
	priv   *big.Int
	Pub    []byte
	aesKey []byte
	iv     []byte
}

// NewCMHandshake 生成一次新的 DH 握手密钥对。
func NewCMHandshake() (*CMHandshake, error) {
	reqKey, err := base64.StdEncoding.DecodeString(keySecretBase64)
	if err != nil {
		return nil, err
	}
	p := CMPrime()
	pMinus1 := new(big.Int).Sub(p, big.NewInt(1))
	priv := new(big.Int).Mod(new(big.Int).SetBytes(RandBytes(32)), pMinus1)
	if priv.Sign() == 0 {
		priv = big.NewInt(2)
	}
	pub := new(big.Int).Exp(big.NewInt(2), priv, p)
	return &CMHandshake{
		priv:   priv,
		Pub:    pub.Bytes(),
		aesKey: reqKey,
		iv:     RandBytes(16),
	}, nil
}

// ClientKey 编码发送给服务端的握手公钥。
func (cm *CMHandshake) ClientKey() (string, error) {
	return AESCBCEncryptBase64(cm.Pub, cm.aesKey, cm.iv)
}

// Decrypt 用服务端公钥派生 AES-256 密钥并解密章节密文（含自动 gzip 解压）。
func (cm *CMHandshake) Decrypt(serverKeyB64, contentB64 string) (string, error) {
	if serverKeyB64 == "" || contentB64 == "" {
		return "", errors.New("缺少密钥或密文")
	}
	serverBytes, err := base64.StdEncoding.DecodeString(serverKeyB64)
	if err != nil {
		return "", err
	}
	p := CMPrime()
	pMinus1 := new(big.Int).Sub(p, big.NewInt(1))
	peer := new(big.Int).SetBytes(serverBytes)
	if peer.Cmp(big.NewInt(1)) <= 0 || peer.Cmp(pMinus1) >= 0 {
		return "", errors.New("服务端 DH 公钥无效")
	}
	shared := new(big.Int).Exp(peer, cm.priv, p).Bytes()
	if len(shared) < 32 {
		return "", errors.New("DH 共享密钥长度不足")
	}
	pt, err := AESCBCDecryptBase64Strict(contentB64, shared[:32])
	if err != nil {
		return "", err
	}
	pt, err = GunzipIfNeeded(pt)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// ---- 随机工具 ----

func RandBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		for i := range b {
			b[i] = byte(i * 7 % 251)
		}
	}
	return b
}

func RandInt(n int) int {
	if n <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func RandInt64(min, max int64) int64 {
	if max <= min {
		return min
	}
	v, err := rand.Int(rand.Reader, big.NewInt(max-min))
	if err != nil {
		return min
	}
	return min + v.Int64()
}

func RandHex(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", n)
	}
	return hex.EncodeToString(b)[:n]
}

func RandAlnum(n int) string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var sb strings.Builder
	sb.Grow(n)
	for range n {
		sb.WriteByte(chars[RandInt(len(chars))])
	}
	return sb.String()
}

func RandDigits(n int) string {
	var sb strings.Builder
	sb.Grow(n)
	for range n {
		sb.WriteByte(byte('0' + RandInt(10)))
	}
	return sb.String()
}

func RandUUID() string {
	b := RandBytes(16)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

func RandIPv6() string {
	parts := make([]string, 8)
	for i := range parts {
		parts[i] = fmt.Sprintf("%04X", RandInt(65536))
	}
	return strings.Join(parts, ":")
}

func RandMAC() string {
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = fmt.Sprintf("%02X", RandInt(256))
	}
	return strings.Join(parts, ":")
}
