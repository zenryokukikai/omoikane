// Package connections holds per-user external account connections
// (issue #166): the OAuth grants a personal librarian uses to act on its
// owner's Google Workspace / Slack with the owner's own permissions.
//
// Secrets at rest: tokens are sealed with AES-256-GCM under a single
// deployment key (KB_CONNECTION_KEY, 32 bytes, base64). No key → the
// feature is off; tokens are never stored in plaintext.
package connections

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

// ErrNoKey reports that no connection key is configured.
var ErrNoKey = errors.New("connections: KB_CONNECTION_KEY not configured")

// Sealer encrypts and decrypts token material.
type Sealer struct{ aead cipher.AEAD }

// NewSealer builds a Sealer from a base64 (std or raw-url) 32-byte key.
func NewSealer(b64 string) (*Sealer, error) {
	if b64 == "" {
		return nil, ErrNoKey
	}
	var key []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err = enc.DecodeString(b64); err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("connections: key is not base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("connections: key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts plaintext. The associated data binds the ciphertext to
// its row (user + provider + field), so a sealed token copied to another
// user's row does not decrypt.
func (s *Sealer) Seal(plaintext, aad string) ([]byte, error) {
	if plaintext == "" {
		return nil, nil
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, []byte(plaintext), []byte(aad)), nil
}

// Open decrypts what Seal produced with the same aad.
func (s *Sealer) Open(sealed []byte, aad string) (string, error) {
	if len(sealed) == 0 {
		return "", nil
	}
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("connections: sealed value too short")
	}
	pt, err := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(aad))
	if err != nil {
		return "", errors.New("connections: token does not decrypt (wrong key or row)")
	}
	return string(pt), nil
}
