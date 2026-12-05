package tests

import (
	"bytes"
	"testing"

	"github.com/abluns/ai-config-backup/internal/crypto"
)

func TestEncryptDecrypt(t *testing.T) {
	plain := []byte("hello 配置备份 world")
	got, err := crypto.Encrypt(plain, "my-password")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !crypto.IsEncrypted(got) {
		t.Fatal("加密结果未标记为加密")
	}
	if bytes.Contains(got, plain) {
		t.Fatal("密文中出现明文")
	}

	out, err := crypto.Decrypt(got, "my-password")
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(out, plain) {
		t.Fatalf("解密结果不符: %q", out)
	}
}

func TestWrongPassword(t *testing.T) {
	got, err := crypto.Encrypt([]byte("secret"), "right")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.Decrypt(got, "wrong"); err != crypto.ErrBadPassword {
		t.Fatalf("期望 crypto.ErrBadPassword, 得到 %v", err)
	}
}

func TestCorruptedData(t *testing.T) {
	got, err := crypto.Encrypt([]byte("secret"), "pass")
	if err != nil {
		t.Fatal(err)
	}
	got[len(got)-1] ^= 0xff
	if _, err := crypto.Decrypt(got, "pass"); err != crypto.ErrBadPassword {
		t.Fatalf("期望 crypto.ErrBadPassword, 得到 %v", err)
	}
}

func TestPlaintextNotEncrypted(t *testing.T) {
	if crypto.IsEncrypted([]byte("PK\x03\x04 plain zip")) {
		t.Fatal("明文被误判为加密")
	}
	if _, err := crypto.Decrypt([]byte("plain"), "pass"); err != crypto.ErrBadPassword {
		t.Fatalf("期望 crypto.ErrBadPassword, 得到 %v", err)
	}
}
