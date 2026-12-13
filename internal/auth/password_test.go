package auth

import (
	"errors"
	"strings"
	"testing"
)

// Cheap parameters keep the test fast; production uses DefaultArgon2.
var testArgon = Argon2Params{MemoryKiB: 1024, Iterations: 1, Parallelism: 1, SaltLen: 16, KeyLen: 32}

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple", testArgon)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=1024,t=1,p=1$") {
		t.Fatalf("unexpected PHC prefix: %s", hash)
	}
	ok, err := VerifyPassword("correct horse battery staple", hash)
	if err != nil || !ok {
		t.Fatalf("correct password rejected: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("correct horse battery stapl", hash)
	if err != nil || ok {
		t.Fatalf("wrong password accepted: ok=%v err=%v", ok, err)
	}
}

func TestHashUsesRandomSalt(t *testing.T) {
	a, _ := HashPassword("same password here", testArgon)
	b, _ := HashPassword("same password here", testArgon)
	if a == b {
		t.Fatal("two hashes of the same password are identical; salt is not random")
	}
}

func TestVerifyReadsParamsFromHash(t *testing.T) {
	// A hash made with other parameters must still verify after defaults change.
	other := Argon2Params{MemoryKiB: 2048, Iterations: 2, Parallelism: 1, SaltLen: 16, KeyLen: 32}
	hash, _ := HashPassword("a long enough password", other)
	if ok, err := VerifyPassword("a long enough password", hash); err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestVerifyRejectsMalformedHashes(t *testing.T) {
	for _, h := range []string{
		"",
		"plaintext",
		"$argon2i$v=19$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=18$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=0,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=99999999,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA", // memory bomb
		"$argon2id$v=19$m=1024,t=1,p=1$!!!$aGFzaGhhc2hoYXNoaGFzaA",
	} {
		if _, err := VerifyPassword("whatever password", h); err == nil {
			t.Errorf("hash %q: expected an error", h)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	tests := []struct {
		pw   string
		want error
	}{
		{"short", ErrPasswordTooShort},
		{"exactly12chr", nil},
		{"ünïcödé-pässwörd", nil},            // counted in characters, not bytes
		{"ééééééééééé", ErrPasswordTooShort}, // 11 characters, 22 bytes
		{strings.Repeat("a", MaxPasswordBytes), nil},
		{strings.Repeat("a", MaxPasswordBytes+1), ErrPasswordTooLong},
	}
	for _, tt := range tests {
		if got := ValidatePassword(tt.pw); !errors.Is(got, tt.want) {
			t.Errorf("ValidatePassword(%q) = %v, want %v", tt.pw, got, tt.want)
		}
	}
}

func TestOverlongPasswordNeverVerifies(t *testing.T) {
	hash, _ := HashPassword("a normal password", testArgon)
	if ok, _ := VerifyPassword(strings.Repeat("x", MaxPasswordBytes+1), hash); ok {
		t.Fatal("overlong password verified")
	}
}
