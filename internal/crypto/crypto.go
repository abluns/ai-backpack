// Package crypto 为快照提供可选的整体 AES-256-GCM 加密。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
)

// 加密参数集中在这里：调整强度只改这一处。
const (
	// magic 用于识别加密文件与校验解密结果。
	magic = "AICFGENC1"
	// saltSize 是 PBKDF2 盐长度。
	saltSize = 16
	// pbkdf2Iterations 是密钥派生的迭代次数，OWASP 建议的量级。
	pbkdf2Iterations = 120000
	// keySize 是派生密钥长度（AES-256）。
	keySize = 32
)

// ErrBadPassword 表示密钥错误或文件损坏。
var ErrBadPassword = errors.New("wrong password or corrupted data")

func deriveKey(password string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, keySize)
}

// Encrypt 用口令加密明文，输出格式：magic + salt + nonce + ciphertext。
func Encrypt(plaintext []byte, password string) ([]byte, error) {
	salt := make([]byte, saltSize)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key, err := deriveKey(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)

	out := make([]byte, 0, len(magic)+len(salt)+len(nonce)+len(ciphertext))
	out = append(out, magic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

// Decrypt 解密 Encrypt 产生的数据。
func Decrypt(data []byte, password string) ([]byte, error) {
	if len(data) < len(magic)+saltSize || string(data[:len(magic)]) != magic {
		return nil, ErrBadPassword
	}
	salt := data[len(magic) : len(magic)+saltSize]
	rest := data[len(magic)+saltSize:]
	key, err := deriveKey(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(rest) < gcm.NonceSize() {
		return nil, ErrBadPassword
	}
	nonce := rest[:gcm.NonceSize()]
	ciphertext := rest[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, ErrBadPassword
	}
	return plaintext, nil
}

// IsEncrypted 判断数据是否为加密快照。
func IsEncrypted(data []byte) bool {
	return len(data) >= len(magic) && string(data[:len(magic)]) == magic
}
