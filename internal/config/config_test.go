package config

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestLoadAPIReportsAllMissingVariables(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("JWT_SIGNING_KEY", "")
	_, err := LoadAPI()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"DATABASE_URL", "JWT_SIGNING_KEY"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}

func TestLoadAPI(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 48)))
	t.Setenv("DATABASE_URL", "postgres://localhost/spanlens")
	t.Setenv("JWT_SIGNING_KEY", key)
	t.Setenv("ACCESS_TOKEN_TTL", "10m")
	t.Setenv("ALLOWED_ORIGINS", "http://localhost:3000, https://app.example.com ,")
	t.Setenv("SECURE_COOKIES", "false")
	t.Setenv("LOG_LEVEL", "debug")

	c, err := LoadAPI()
	if err != nil {
		t.Fatal(err)
	}
	if c.AccessTokenTTL != 10*time.Minute || len(c.JWTSigningKey) != 48 || c.SecureCookies {
		t.Fatalf("config = %+v", c)
	}
	if len(c.AllowedOrigins) != 2 || c.AllowedOrigins[1] != "https://app.example.com" {
		t.Fatalf("origins = %q", c.AllowedOrigins)
	}
}

func TestLoadAPIRejectsBadValues(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/spanlens")
	t.Setenv("JWT_SIGNING_KEY", base64.StdEncoding.EncodeToString([]byte("too-short")))
	t.Setenv("ACCESS_TOKEN_TTL", "2h")
	t.Setenv("SECURE_COOKIES", "maybe")
	_, err := LoadAPI()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"at least 32 bytes", "ACCESS_TOKEN_TTL", "SECURE_COOKIES"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}
