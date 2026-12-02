package fqapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	masterKeyHex    = "ac25c67ddd8f38c1b37a2348828e222e"
	keySecretBase64 = "rCXGfd2POMGzeiNIgo4iLg=="
)

func decryptContentKey(encB64 string) (string, error) {
	key, err := hex.DecodeString(masterKeyHex)
	if err != nil {
		return "", err
	}
	pt, err := aesCBCDecryptBase64(encB64, key)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(pt)), nil
}

// DecryptChapter 解密章节正文。
func DecryptChapter(encB64, keyHex string) (string, error) {
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return "", err
	}
	pt, err := aesCBCDecryptBase64(encB64, key)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func aesCBCDecryptBase64(encB64 string, key []byte) ([]byte, error) {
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
	return pkcs7Unpad(pt)
}

func aesCBCEncryptBase64(plain, key, iv []byte) (string, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	padded := pkcs7Pad(plain, blk.BlockSize())
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ct, padded)
	out := append(append([]byte(nil), iv...), ct...)
	return base64.StdEncoding.EncodeToString(out), nil
}

// registerKeyContentPure 按 App 真实形态（device_id 十六进制逐字节反转）构造 registerkey 内容。
func registerKeyContentPure(deviceID string) (string, error) {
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
	return aesCBCEncryptBase64(plain, key, randomCryptoBytes(16))
}

// registerKeyContentLegacy 使用旧构造方式生成 registerkey 内容（作为保底）。
func registerKeyContentLegacy(deviceID string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(keySecretBase64)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 16)
	for i := range iv {
		iv[i] = byte(i * 7 % 256)
	}
	digits := fmt.Sprintf("%016x", mustAtoi64(deviceID))
	return aesCBCEncryptBase64([]byte(digits), key, iv)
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

func pkcs7Unpad(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("空数据")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > len(b) || n > aes.BlockSize {
		return nil, errors.New("填充非法")
	}
	return b[:len(b)-n], nil
}

func randomCryptoBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		for i := range b {
			b[i] = byte(i * 7 % 251)
		}
	}
	return b
}

func mustAtoi64(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}
