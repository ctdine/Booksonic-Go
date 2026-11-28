package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
)

// Credentials protects the recoverable password required by Subsonic tokens.
type Credentials struct {
	aead cipher.AEAD
}

func NewCredentials(key []byte) (*Credentials, error) {
	if len(key) != 32 {
		return nil, errors.New("credential encryption key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create credential cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create credential encryption: %w", err)
	}
	return &Credentials{aead: aead}, nil
}

func (c *Credentials) Encrypt(username, password string) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate credential nonce: %w", err)
	}
	return c.aead.Seal(nonce, nonce, []byte(password), []byte(username)), nil
}

func (c *Credentials) Decrypt(username string, encrypted []byte) (string, error) {
	if len(encrypted) < c.aead.NonceSize() {
		return "", errors.New("encrypted credential is too short")
	}
	nonce, ciphertext := encrypted[:c.aead.NonceSize()], encrypted[c.aead.NonceSize():]
	password, err := c.aead.Open(nil, nonce, ciphertext, []byte(username))
	if err != nil {
		return "", fmt.Errorf("decrypt credential: %w", err)
	}
	return string(password), nil
}

func VerifyPassword(stored, supplied string) bool {
	expected := sha256.Sum256([]byte(stored))
	actual := sha256.Sum256([]byte(supplied))
	return subtle.ConstantTimeCompare(expected[:], actual[:]) == 1
}

func VerifyToken(password, salt, token string) bool {
	if salt == "" {
		return false
	}
	actual, err := hex.DecodeString(token)
	if err != nil || len(actual) != md5.Size {
		return false
	}
	// Subsonic clients define their token as MD5(password + salt).
	expected := md5.Sum([]byte(password + salt))
	return subtle.ConstantTimeCompare(expected[:], actual) == 1
}
