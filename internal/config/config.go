// Package config loads Spanlens settings from environment variables.
//
// Every binary calls one Load function at startup. Missing or invalid values
// are collected and reported together, so a bad deployment fails once with a
// complete list instead of one variable at a time.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Common holds settings shared by all three binaries.
type Common struct {
	LogLevel        slog.Level
	HTTPAddr        string        // health, readiness and metrics (and the API itself for cmd/api)
	ShutdownTimeout time.Duration // how long to drain on SIGTERM before exiting
}

// API holds settings for cmd/api.
type API struct {
	Common
	DatabaseURL     string
	JWTSigningKey   []byte
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	AllowedOrigins  []string // browser origins allowed to call the API with credentials
	SecureCookies   bool     // false only for local http development
	DBQueryTimeout  time.Duration
}

// Ingest holds settings for cmd/ingest. The OTLP receivers arrive in phase 2.
type Ingest struct {
	Common
}

// Processor holds settings for cmd/processor. The consumer arrives in phase 2.
type Processor struct {
	Common
}

type loader struct {
	errs []error
}

func (l *loader) str(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func (l *loader) required(key string) string {
	v := l.str(key, "")
	if v == "" {
		l.errs = append(l.errs, fmt.Errorf("%s is required", key))
	}
	return v
}

func (l *loader) duration(key string, def time.Duration) time.Duration {
	raw := l.str(key, "")
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		l.errs = append(l.errs, fmt.Errorf("%s must be a positive duration like 15m, got %q", key, raw))
		return def
	}
	return d
}

func (l *loader) boolean(key string, def bool) bool {
	raw := l.str(key, "")
	if raw == "" {
		return def
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s must be true or false, got %q", key, raw))
		return def
	}
	return b
}

func (l *loader) level(key string) slog.Level {
	var lvl slog.Level
	raw := l.str(key, "info")
	if err := lvl.UnmarshalText([]byte(raw)); err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s must be debug, info, warn or error, got %q", key, raw))
		return slog.LevelInfo
	}
	return lvl
}

func (l *loader) list(key string) []string {
	raw := l.str(key, "")
	if raw == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (l *loader) err() error { return errors.Join(l.errs...) }

func (l *loader) common(defaultAddr string) Common {
	return Common{
		LogLevel:        l.level("LOG_LEVEL"),
		HTTPAddr:        l.str("HTTP_ADDR", defaultAddr),
		ShutdownTimeout: l.duration("SHUTDOWN_TIMEOUT", 20*time.Second),
	}
}

// LoadAPI reads the configuration for cmd/api.
func LoadAPI() (API, error) {
	l := &loader{}
	c := API{
		Common:          l.common(":8080"),
		DatabaseURL:     l.required("DATABASE_URL"),
		AccessTokenTTL:  l.duration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL: l.duration("REFRESH_TOKEN_TTL", 30*24*time.Hour),
		AllowedOrigins:  l.list("ALLOWED_ORIGINS"),
		SecureCookies:   l.boolean("SECURE_COOKIES", true),
		DBQueryTimeout:  l.duration("DB_QUERY_TIMEOUT", 5*time.Second),
	}
	if raw := l.required("JWT_SIGNING_KEY"); raw != "" {
		key, err := decodeKey(raw)
		switch {
		case err != nil:
			l.errs = append(l.errs, fmt.Errorf("JWT_SIGNING_KEY: %w", err))
		case len(key) < 32:
			l.errs = append(l.errs, fmt.Errorf("JWT_SIGNING_KEY must decode to at least 32 bytes, got %d", len(key)))
		default:
			c.JWTSigningKey = key
		}
	}
	if c.AccessTokenTTL > time.Hour {
		l.errs = append(l.errs, errors.New("ACCESS_TOKEN_TTL must be at most 1h (access tokens are meant to be short-lived)"))
	}
	return c, l.err()
}

// LoadIngest reads the configuration for cmd/ingest.
func LoadIngest() (Ingest, error) {
	l := &loader{}
	c := Ingest{Common: l.common(":8081")}
	return c, l.err()
}

// LoadProcessor reads the configuration for cmd/processor.
func LoadProcessor() (Processor, error) {
	l := &loader{}
	c := Processor{Common: l.common(":8082")}
	return c, l.err()
}

// decodeKey accepts standard or URL-safe base64, with or without padding.
func decodeKey(raw string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(raw); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("must be base64 encoded (generate one with: openssl rand -base64 48)")
}
