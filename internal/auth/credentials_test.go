package auth

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"testing"
)

func TestCredentialEncryption(t *testing.T) {
	credentials, err := NewCredentials(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	first, err := credentials.Encrypt("user", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	second, err := credentials.Encrypt("user", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) || bytes.Contains(first, []byte("test-password")) {
		t.Fatal("encrypted credentials should use a random nonce and not contain the password")
	}
	password, err := credentials.Decrypt("user", first)
	if err != nil || password != "test-password" {
		t.Fatalf("decrypt: password mismatch or error: %v", err)
	}
	if _, err := credentials.Decrypt("other-user", first); err == nil {
		t.Fatal("credential was accepted for a different username")
	}
	first[len(first)-1] ^= 1
	if _, err := credentials.Decrypt("user", first); err == nil {
		t.Fatal("tampered credential was accepted")
	}
	if _, err := credentials.Decrypt("user", []byte{1}); err == nil {
		t.Fatal("truncated credential was accepted")
	}
}

func TestCredentialKey(t *testing.T) {
	if _, err := NewCredentials(make([]byte, 16)); err == nil {
		t.Fatal("a key shorter than 32 bytes was accepted")
	}
}

func TestVerifyPassword(t *testing.T) {
	if !VerifyPassword("test-password", "test-password") || VerifyPassword("test-password", "wrong") {
		t.Fatal("password verification returned an incorrect result")
	}
}

func TestVerifyToken(t *testing.T) {
	token := md5.Sum([]byte("test-passwordsalt"))
	valid := hex.EncodeToString(token[:])
	if !VerifyToken("test-password", "salt", valid) {
		t.Fatal("valid token was rejected")
	}
	for _, test := range []struct {
		password string
		salt     string
		token    string
	}{
		{"wrong", "salt", valid},
		{"test-password", "wrong", valid},
		{"test-password", "", valid},
		{"test-password", "salt", "not-hex"},
		{"test-password", "salt", "00"},
	} {
		if VerifyToken(test.password, test.salt, test.token) {
			t.Fatalf("invalid token was accepted: %#v", test)
		}
	}
}
