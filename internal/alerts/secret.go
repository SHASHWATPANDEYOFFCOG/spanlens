package alerts

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// SecretPrefix marks a Standard Webhooks signing secret.
const SecretPrefix = "whsec_"

// secretBytes is the signing key length. Standard Webhooks allows 24-64.
const secretBytes = 32

// GenerateSecret returns a new signing secret as "whsec_" plus base64 key
// bytes, the format Standard Webhooks libraries accept directly.
func GenerateSecret() (string, error) {
	b := make([]byte, secretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate webhook secret: %w", err)
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(b), nil
}

// secretKey decodes a "whsec_" secret into its HMAC key bytes.
func secretKey(secret string) ([]byte, error) {
	raw, ok := strings.CutPrefix(secret, SecretPrefix)
	if !ok {
		return nil, errors.New("webhook secret must start with " + SecretPrefix)
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("webhook secret: %w", err)
	}
	if len(key) < 24 || len(key) > 64 {
		return nil, fmt.Errorf("webhook secret must decode to 24-64 bytes, got %d", len(key))
	}
	return key, nil
}

// Box encrypts webhook secrets at rest with AES-256-GCM. GCM authenticates
// as well as encrypts, so a modified ciphertext fails to open instead of
// decrypting to garbage. The tenant ID is bound in as associated data: a
// ciphertext copied into another tenant's row does not open.
type Box struct{ aead cipher.AEAD }

// NewBox builds a Box from MASTER_ENCRYPTION_KEY (32 bytes).
func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("encryption key must be 32 bytes, got %d", len(key))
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

// Seal encrypts plaintext for tenant. Output: nonce || ciphertext || tag.
// The 96-bit nonce is random; at the number of secrets a control plane
// stores, collisions are not a practical concern.
func (b *Box) Seal(plaintext, tenant []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plaintext, tenant), nil
}

// ErrUndecryptable means a stored secret did not authenticate: wrong key,
// wrong tenant or a modified row.
var ErrUndecryptable = errors.New("stored secret could not be decrypted")

// Open decrypts a Seal output for tenant.
func (b *Box) Open(sealed, tenant []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead() {
		return nil, ErrUndecryptable
	}
	out, err := b.aead.Open(nil, sealed[:n], sealed[n:], tenant)
	if err != nil {
		return nil, ErrUndecryptable
	}
	return out, nil
}
