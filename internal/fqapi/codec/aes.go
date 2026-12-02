package codec

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	masterKeyHex    = "ac25c67ddd8f38c1b37a2348828e222e"
	keySecretBase64 = "rCXGfd2POMGzeiNIgo4iLg=="
	maxGunzipBytes  = 16 << 20 // 16 MiB 防 gzip 炸弹上限
)

// DecryptContentKey 解密 registerkey 返回的内容密钥（返回大写 hex）。
func DecryptContentKey(encB64 string) (string, error) {
	key, err := hex.DecodeString(masterKeyHex)
	if err != nil {
		return "", err
	}
	pt, err := AESCBCDecryptBase64Strict(encB64, key)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(pt)), nil
}

// DecryptChapter 解密章节正文（AES-128-CBC + PKCS7 + 自动 GZIP 解压）。
func DecryptChapter(encB64, keyHex string) (string, error) {
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return "", err
	}
	pt, err := aesCBCDecryptRaw(encB64, key)
	if err != nil {
		return "", err
	}
	pt = pkcs7UnpadLoose(pt)
	pt, err = GunzipIfNeeded(pt)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// AESCBCDecryptBase64Strict 使用严格 PKCS7 校验解密 base64(iv||ct)。
func AESCBCDecryptBase64Strict(encB64 string, key []byte) ([]byte, error) {
	pt, err := aesCBCDecryptRaw(encB64, key)
	if err != nil {
		return nil, err
	}
	return pkcs7UnpadStrict(pt)
}

func aesCBCDecryptRaw(encB64 string, key []byte) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(encB64)
	if err != nil {
		return nil, err
	}
	if len(raw) < 32 {
		return nil, errors.New("密文数据过短")
	}
	iv, ct := raw[:16], raw[16:]
	if len(ct)%aes.BlockSize != 0 {
		return nil, errors.New("密文块长度非法")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pt := make([]byte, len(ct))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(pt, ct)
	return pt, nil
}

// AESCBCEncryptBase64 加密明文并输出 base64(iv||ct)。
func AESCBCEncryptBase64(plain, key, iv []byte) (string, error) {
	ct, err := aesCBCEncryptRaw(plain, key, iv)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(append([]byte(nil), iv...), ct...)), nil
}

func aesCBCEncryptRaw(plain, key, iv []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	padded := pkcs7Pad(plain, blk.BlockSize())
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ct, padded)
	return ct, nil
}

// GzipBytes 使用标准 gzip 压缩字节。
func GzipBytes(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(data); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// GunzipIfNeeded 当明文带有 gzip 魔数（0x1f 0x8b）时自动解压。
func GunzipIfNeeded(pt []byte) ([]byte, error) {
	if len(pt) < 2 || pt[0] != 0x1f || pt[1] != 0x8b {
		return pt, nil
	}
	gr, err := gzip.NewReader(bytes.NewReader(pt))
	if err != nil {
		return nil, fmt.Errorf("章节 gzip 解压失败: %w", err)
	}
	defer gr.Close()
	out, err := io.ReadAll(io.LimitReader(gr, maxGunzipBytes+1))
	if err != nil {
		return nil, fmt.Errorf("章节 gzip 读取失败: %w", err)
	}
	if len(out) > maxGunzipBytes {
		return nil, errors.New("章节解压后超出大小限制")
	}
	return out, nil
}

// RegisterKeyContentPure 按 App 真实形态（device_id 十六进制逐字节反转）构造 registerkey 内容。
func RegisterKeyContentPure(deviceID string) (string, error) {
	n, err := strconv.ParseUint(deviceID, 10, 64)
	if err != nil {
		return "", fmt.Errorf("device_id 非数字: %q", deviceID)
	}
	h := fmt.Sprintf("%032x", n)
	reversed := make([]byte, 0, len(h))
	for i := len(h); i >= 2; i -= 2 {
		reversed = append(reversed, h[i-2], h[i-1])
	}
	plain, err := hex.DecodeString(string(reversed))
	if err != nil {
		return "", err
	}
	key, err := base64.StdEncoding.DecodeString(keySecretBase64)
	if err != nil {
		return "", err
	}
	return AESCBCEncryptBase64(plain, key, RandBytes(16))
}

// RegisterKeyContentLegacy 使用旧构造方式生成 registerkey 内容（保底用）。
func RegisterKeyContentLegacy(deviceID string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(keySecretBase64)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 16)
	for i := range iv {
		iv[i] = byte(i * 7 % 256)
	}
	v, _ := strconv.ParseInt(deviceID, 10, 64)
	return AESCBCEncryptBase64([]byte(fmt.Sprintf("%016x", v)), key, iv)
}

func pkcs7Pad(b []byte, size int) []byte {
	n := size - len(b)%size
	out := make([]byte, len(b)+n)
	copy(out, b)
	for i := len(b); i < len(out); i++ {
		out[i] = byte(n)
	}
	return out
}

func pkcs7UnpadStrict(b []byte) ([]byte, error) {
	if len(b) == 0 || len(b)%aes.BlockSize != 0 {
		return nil, errors.New("密文填充长度非法")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > aes.BlockSize || n > len(b) {
		return nil, errors.New("填充非法")
	}
	for i := len(b) - n; i < len(b); i++ {
		if int(b[i]) != n {
			return nil, errors.New("填充字节不一致")
		}
	}
	return b[:len(b)-n], nil
}

func pkcs7UnpadLoose(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	n := int(b[len(b)-1])
	if n > 0 && n <= aes.BlockSize && n <= len(b) {
		return b[:len(b)-n]
	}
	return b
}
