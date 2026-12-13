package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var testKey = bytes.Repeat([]byte("k"), 32)

func newIssuer(t *testing.T, now time.Time) *TokenIssuer {
	t.Helper()
	iss, err := NewTokenIssuer(testKey, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	iss.now = func() time.Time { return now }
	return iss
}

func TestIssueAndVerify(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	iss := newIssuer(t, now)
	user, tenant := uuid.New(), uuid.New()

	raw, exp, err := iss.Issue(user, tenant, RoleDeveloper)
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("expiry = %v", exp)
	}
	c, err := iss.Verify(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := c.UserID(); got != user || c.TenantID != tenant || c.Role != RoleDeveloper {
		t.Fatalf("claims = %+v", c)
	}
}

func TestVerifyRejectsExpired(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	iss := newIssuer(t, now)
	raw, _, _ := iss.Issue(uuid.New(), uuid.New(), RoleViewer)

	iss.now = func() time.Time { return now.Add(15*time.Minute + 29*time.Second) }
	if _, err := iss.Verify(raw); err != nil {
		t.Fatalf("token inside the 30s leeway rejected: %v", err)
	}
	iss.now = func() time.Time { return now.Add(15*time.Minute + 31*time.Second) }
	if _, err := iss.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token: err = %v", err)
	}
}

func TestVerifyRejectsWrongKey(t *testing.T) {
	now := time.Now()
	raw, _, _ := newIssuer(t, now).Issue(uuid.New(), uuid.New(), RoleViewer)
	other, _ := NewTokenIssuer(bytes.Repeat([]byte("x"), 32), time.Minute)
	if _, err := other.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v", err)
	}
}

func TestVerifyRejectsAlgNone(t *testing.T) {
	iss := newIssuer(t, time.Now())
	claims := Claims{TenantID: uuid.New(), Role: RoleOwner, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: tokenIssuer, Audience: jwt.ClaimStrings{tokenAudience}, Subject: uuid.NewString(),
		IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := iss.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("alg=none token accepted: %v", err)
	}
}

func TestVerifyRejectsTamperedClaims(t *testing.T) {
	iss := newIssuer(t, time.Now())
	raw, _, _ := iss.Issue(uuid.New(), uuid.New(), RoleViewer)
	parts := strings.Split(raw, ".")
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	payload = bytes.Replace(payload, []byte(`"viewer"`), []byte(`"owner"`), 1)
	parts[1] = base64.RawURLEncoding.EncodeToString(payload)
	if _, err := iss.Verify(strings.Join(parts, ".")); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered token accepted: %v", err)
	}
}

func TestVerifyRejectsUnknownRole(t *testing.T) {
	iss := newIssuer(t, time.Now())
	raw, _, _ := iss.Issue(uuid.New(), uuid.New(), Role("superuser"))
	if _, err := iss.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("unknown role accepted: %v", err)
	}
}

func TestNewTokenIssuerRejectsShortKey(t *testing.T) {
	if _, err := NewTokenIssuer(make([]byte, 31), time.Minute); err == nil {
		t.Fatal("31-byte key accepted")
	}
}

func TestRoleOrdering(t *testing.T) {
	tests := []struct {
		r, min Role
		want   bool
	}{
		{RoleOwner, RoleAdmin, true},
		{RoleAdmin, RoleAdmin, true},
		{RoleDeveloper, RoleAdmin, false},
		{RoleViewer, RoleViewer, true},
		{RoleViewer, RoleDeveloper, false},
		{Role(""), RoleViewer, false},
		{Role("root"), RoleViewer, false},
	}
	for _, tt := range tests {
		if got := tt.r.AtLeast(tt.min); got != tt.want {
			t.Errorf("%q.AtLeast(%q) = %v, want %v", tt.r, tt.min, got, tt.want)
		}
	}
}

func TestRefreshTokens(t *testing.T) {
	a, ha, err := NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := NewRefreshToken()
	if a == b {
		t.Fatal("refresh tokens repeat")
	}
	if len(a) != 43 { // 32 bytes, unpadded base64url
		t.Fatalf("len = %d", len(a))
	}
	if !bytes.Equal(ha, HashRefreshToken(a)) || len(ha) != 32 {
		t.Fatal("hash mismatch")
	}
}
