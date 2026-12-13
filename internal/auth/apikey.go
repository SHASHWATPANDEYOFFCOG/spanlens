package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
)

// KeyKind separates keys that can only write telemetry from keys that can
// only read it, so a leaked ingest key (often embedded in an app's config)
// cannot be used to read a tenant's data.
type KeyKind string

const (
	KeyIngest KeyKind = "ingest"
	KeyQuery  KeyKind = "query"
)

// Valid reports whether k is a known kind.
func (k KeyKind) Valid() bool { return k == KeyIngest || k == KeyQuery }

// API key format: sl_<kind>_<prefix>_<secret>
//
//   - prefix: 8 lowercase hex characters, stored in plain text and unique,
//     used to find the key row and to show the key in the UI.
//   - secret: 48 lowercase hex characters (192 bits of randomness).
//
// Only the SHA-256 of the whole key is stored. A fast hash is appropriate
// because the secret is random, not chosen by a person, and ingest verifies
// a key on every request.
var apiKeyPattern = regexp.MustCompile(`^sl_(ingest|query)_([0-9a-f]{8})_([0-9a-f]{48})$`)

const (
	prefixBytes = 4
	secretBytes = 24
)

// ErrMalformedKey means the string is not a Spanlens API key at all.
var ErrMalformedKey = errors.New("malformed API key")

// GeneratedKey is a new key. Plaintext is shown to the user exactly once.
type GeneratedKey struct {
	Kind      KeyKind
	Prefix    string
	Plaintext string
	Hash      []byte
}

// GenerateAPIKey creates a new random key of the given kind.
func GenerateAPIKey(kind KeyKind) (GeneratedKey, error) {
	if !kind.Valid() {
		return GeneratedKey{}, fmt.Errorf("unknown key kind %q", kind)
	}
	buf := make([]byte, prefixBytes+secretBytes)
	if _, err := rand.Read(buf); err != nil {
		return GeneratedKey{}, fmt.Errorf("read random bytes: %w", err)
	}
	prefix := hex.EncodeToString(buf[:prefixBytes])
	plaintext := fmt.Sprintf("sl_%s_%s_%s", kind, prefix, hex.EncodeToString(buf[prefixBytes:]))
	return GeneratedKey{Kind: kind, Prefix: prefix, Plaintext: plaintext, Hash: HashAPIKey(plaintext)}, nil
}

// ParsedKey is the public part of a presented key.
type ParsedKey struct {
	Kind   KeyKind
	Prefix string
}

// ParseAPIKey checks the format without touching storage.
func ParseAPIKey(s string) (ParsedKey, error) {
	m := apiKeyPattern.FindStringSubmatch(s)
	if m == nil {
		return ParsedKey{}, ErrMalformedKey
	}
	return ParsedKey{Kind: KeyKind(m[1]), Prefix: m[2]}, nil
}

// HashAPIKey returns the stored form of a key.
func HashAPIKey(plaintext string) []byte {
	sum := sha256.Sum256([]byte(plaintext))
	return sum[:]
}

// APIKeyMatches compares a presented key with a stored hash in constant time.
func APIKeyMatches(plaintext string, storedHash []byte) bool {
	return subtle.ConstantTimeCompare(HashAPIKey(plaintext), storedHash) == 1
}
