package codec

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"testing"
)

func TestDecryptChapterAutoGunzip(t *testing.T) {
	keyHex := "00112233445566778899AABBCCDDEEFF"
	key, _ := hex.DecodeString(keyHex)
	gz, err := GzipBytes([]byte("<p>压缩后的章节正文内容</p>"))
	if err != nil {
		t.Fatalf("GzipBytes: %v", err)
	}
	enc, err := AESCBCEncryptBase64(gz, key, make([]byte, 16))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	plain, err := DecryptChapter(enc, keyHex)
	if err != nil {
		t.Fatalf("DecryptChapter: %v", err)
	}
	if plain != "<p>压缩后的章节正文内容</p>" {
		t.Fatalf("解压后正文不对: %q", plain)
	}
}

func TestTTEncryptAndCMHandshake(t *testing.T) {
	out, err := TTEncrypt([]byte(`{"magic_tag":"ss_app_log"}`))
	if err != nil {
		t.Fatalf("TTEncrypt: %v", err)
	}
	if !bytes.HasPrefix(out, TTMagic) || len(out) <= len(TTMagic)+32 {
		t.Fatalf("TTEncrypt 输出格式异常: len=%d", len(out))
	}

	cm, err := NewCMHandshake()
	if err != nil {
		t.Fatalf("NewCMHandshake: %v", err)
	}
	p := CMPrime()
	serverPriv := big.NewInt(1234567890123456789)
	serverPub := new(big.Int).Exp(big.NewInt(2), serverPriv, p)
	clientPub := new(big.Int).SetBytes(cm.Pub)
	shared := new(big.Int).Exp(clientPub, serverPriv, p).Bytes()

	gzPlain, _ := GzipBytes([]byte("DH 握手解密的正文内容"))
	enc, err := AESCBCEncryptBase64(gzPlain, shared[:32], make([]byte, 16))
	if err != nil {
		t.Fatalf("encrypt with DH shared key: %v", err)
	}
	got, err := cm.Decrypt(base64.StdEncoding.EncodeToString(serverPub.Bytes()), enc)
	if err != nil || got != "DH 握手解密的正文内容" {
		t.Fatalf("CM DH 解密失败: got=%q err=%v", got, err)
	}
}

func TestCleanContentAndStripTitlePrefix(t *testing.T) {
	cleaned := CleanContent("<h1>第一章 启程</h1><p>第一段&nbsp;内容</p><p>第二段</p>")
	stripped := StripTitlePrefix("第一章 启程", cleaned)
	if stripped != "第一段内容\n\n第二段" {
		t.Fatalf("清洗与去标题异常: %q", stripped)
	}
}
