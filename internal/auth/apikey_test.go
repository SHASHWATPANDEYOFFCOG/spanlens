package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestGenerateAndParseAPIKey(t *testing.T) {
	for _, kind := range []KeyKind{KeyIngest, KeyQuery} {
		k, err := GenerateAPIKey(kind)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(k.Plaintext, "sl_"+string(kind)+"_"+k.Prefix+"_") {
			t.Fatalf("plaintext %q does not start with kind and prefix", k.Plaintext)
		}
		p, err := ParseAPIKey(k.Plaintext)
		if err != nil {
			t.Fatal(err)
		}
		if p.Kind != kind || p.Prefix != k.Prefix {
			t.Fatalf("parsed %+v from %q", p, k.Plaintext)
		}
		if !APIKeyMatches(k.Plaintext, k.Hash) {
			t.Fatal("key does not match its own hash")
		}
		if APIKeyMatches(k.Plaintext+"0", k.Hash) {
			t.Fatal("modified key matched")
		}
	}
}

func TestGenerateAPIKeyIsRandom(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		k, _ := GenerateAPIKey(KeyQuery)
		if seen[k.Plaintext] {
			t.Fatal("duplicate key generated")
		}
		seen[k.Plaintext] = true
	}
}

func TestGenerateAPIKeyRejectsUnknownKind(t *testing.T) {
	if _, err := GenerateAPIKey("admin"); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestParseAPIKeyRejectsMalformed(t *testing.T) {
	valid, _ := GenerateAPIKey(KeyIngest)
	for _, s := range []string{
		"",
		"sl_ingest_",
		"sl_admin_0123abcd_" + strings.Repeat("a", 48),
		"sl_ingest_0123ABCD_" + strings.Repeat("a", 48), // uppercase prefix
		"sl_ingest_0123abc_" + strings.Repeat("a", 48),  // short prefix
		"sl_ingest_0123abcd_" + strings.Repeat("a", 47), // short secret
		"sl_ingest_0123abcd_" + strings.Repeat("g", 48), // not hex
		valid.Plaintext + "\n",
		" " + valid.Plaintext,
	} {
		if _, err := ParseAPIKey(s); !errors.Is(err, ErrMalformedKey) {
			t.Errorf("ParseAPIKey(%q) err = %v", s, err)
		}
	}
}
