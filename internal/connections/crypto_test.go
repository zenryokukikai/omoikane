package connections

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func testKey(t *testing.T) string {
	t.Helper()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return base64.StdEncoding.EncodeToString(k)
}

func TestSealRoundTripAndAADBinding(t *testing.T) {
	s, err := NewSealer(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := s.Seal("refresh-123", "alice/google/refresh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), "refresh-123") {
		t.Fatal("ciphertext contains the plaintext")
	}
	if pt, err := s.Open(ct, "alice/google/refresh"); err != nil || pt != "refresh-123" {
		t.Fatalf("Open = %q, %v", pt, err)
	}
	// Copied to another user's row: must not decrypt.
	if _, err := s.Open(ct, "bob/google/refresh"); err == nil {
		t.Fatal("ciphertext decrypted under a different row binding")
	}
	// Another key: must not decrypt.
	s2, _ := NewSealer(testKey(t))
	if _, err := s2.Open(ct, "alice/google/refresh"); err == nil {
		t.Fatal("ciphertext decrypted under a different key")
	}
}

func TestNewSealerRejectsBadKeys(t *testing.T) {
	if _, err := NewSealer(""); err != ErrNoKey {
		t.Fatalf("empty key: %v", err)
	}
	if _, err := NewSealer(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := NewSealer("not base64 !!"); err == nil {
		t.Fatal("non-base64 key accepted")
	}
}
