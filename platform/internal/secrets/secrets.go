// Package secrets encrypts Worker secrets at rest with AES-256-GCM.
// The key comes from HOMEFLARE_SECRET_KEY (32 bytes, base64).
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

type Cipher struct{ aead cipher.AEAD }

// New parses a base64 (standard or URL, padded or not) 32-byte key.
func New(key string) (*Cipher, error) {
	var raw []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err = enc.DecodeString(key); err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("secret key isn't base64: %w", err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("secret key must be 32 bytes, got %d", len(raw))
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// GenerateKey returns a new random key in the format New accepts.
func GenerateKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Seal encrypts value, binding it to app and name so a ciphertext can't be
// moved to another secret.
func (c *Cipher) Seal(app, name, value string) []byte {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return c.aead.Seal(nonce, nonce, []byte(value), aad(app, name))
}

var ErrDecrypt = errors.New("can't decrypt secret (wrong HOMEFLARE_SECRET_KEY?)")

func (c *Cipher) Open(app, name string, sealed []byte) (string, error) {
	n := c.aead.NonceSize()
	if len(sealed) < n {
		return "", ErrDecrypt
	}
	plain, err := c.aead.Open(nil, sealed[:n], sealed[n:], aad(app, name))
	if err != nil {
		return "", ErrDecrypt
	}
	return string(plain), nil
}

func aad(app, name string) []byte { return []byte("homeflare-secret\x00" + app + "\x00" + name) }
