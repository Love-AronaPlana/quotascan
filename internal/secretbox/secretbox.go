// Package secretbox encrypts credentials at rest with AES-256-GCM and
// produces the short hints that may be shown in the UI.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// KeyLen is the required master key length in bytes.
const KeyLen = 32

// ErrDecrypt is returned when a stored value cannot be read.
var ErrDecrypt = errors.New("cannot decrypt secret: wrong master key or corrupted data")

// Box seals and opens secrets with one master key.
type Box struct {
	aead cipher.AEAD
}

// New builds a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != KeyLen {
		return nil, fmt.Errorf("master key must be %d bytes, got %d", KeyLen, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plain. The aad binds the ciphertext to its purpose, so a
// value cannot be moved to another row or column.
func (b *Box) Seal(plain, aad string) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, []byte(plain), []byte(aad)), nil
}

// Open decrypts a value produced by Seal with the same aad.
func (b *Box) Open(sealed []byte, aad string) (string, error) {
	ns := b.aead.NonceSize()
	if len(sealed) < ns {
		return "", ErrDecrypt
	}
	plain, err := b.aead.Open(nil, sealed[:ns], sealed[ns:], []byte(aad))
	if err != nil {
		return "", ErrDecrypt
	}
	return string(plain), nil
}

// GenerateKey returns a new random master key.
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeyLen)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, nil
}

// EncodeKey renders a key as base64 for storage in a key file or env var.
func EncodeKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}

// ParseKey accepts base64 (standard or URL-safe, padded or not) or hex.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty master key")
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		if key, err := enc.DecodeString(s); err == nil && len(key) == KeyLen {
			return key, nil
		}
	}
	if key, err := hex.DecodeString(s); err == nil && len(key) == KeyLen {
		return key, nil
	}
	return nil, fmt.Errorf("master key must decode to %d bytes (base64 or hex)", KeyLen)
}

// Fingerprint identifies a key without revealing it, for startup warnings.
func Fingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:4])
}

var knownPrefixes = []string{
	"sk-", "nap_", "pk-", "xoxb-", "xoxp-", "ghp_", "github_pat_", "glpat-", "Bearer ",
	"SPT_", "AT_",
}

// Mask returns a hint that is safe to show in the UI and logs. It reveals at
// most a known prefix (or two characters) and the last four characters.
func Mask(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// A short value would give away most of itself, so nothing is revealed.
	if len(s) < 12 {
		return "…"
	}
	if u, err := url.Parse(s); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host + "/…"
	}
	prefix := ""
	for _, p := range knownPrefixes {
		if strings.HasPrefix(s, p) {
			prefix = p
			break
		}
	}
	if prefix == "" {
		if len(s) >= 2 {
			prefix = s[:2]
		} else {
			prefix = s
		}
	}
	if len(s) <= len(prefix)+4 {
		return prefix + "…"
	}
	return prefix + "…" + s[len(s)-4:]
}
