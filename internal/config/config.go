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
	"net/url"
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

	ClickHouseDSN        string
	RedisURL             string // optional: panel cache
	QueryMaxRange        time.Duration
	QueryDefaultRange    time.Duration
	QueryMaxExecution    time.Duration
	QueryMaxRowsToRead   int
	AlertEvalInterval    time.Duration
	MasterEncryptionKey  []byte // encrypts alert webhook secrets; 32 bytes
	AllowPrivateWebhooks bool   // only for local development
	AppURL               string // public web app URL, for trace links in alert notifications; optional
	// SamplingPolicyRefresh mirrors the processor's setting (same variable),
	// so the settings API can say when a sampling change takes effect.
	SamplingPolicyRefresh time.Duration
}

// Ingest holds settings for cmd/ingest.
type Ingest struct {
	Common
	DatabaseURL     string
	RedisURL        string
	KafkaBrokers    []string
	OTLPHTTPAddr    string
	OTLPGRPCAddr    string
	ProduceTimeout  time.Duration
	RedactKeys      []string // attribute keys dropped at ingest; empty means the defaults
	MaskCardNumbers bool
}

// Processor holds settings for cmd/processor.
type Processor struct {
	Common
	DatabaseURL   string // sampling policies
	ClickHouseDSN string
	KafkaBrokers  []string
	ConsumerGroup string

	SamplerMaxTraces        int
	SamplerMaxSpansPerTrace int
	SamplerDecisionWait     time.Duration // default when a tenant has no policy row
	PolicyRefresh           time.Duration

	WriterBatchRows     int
	WriterFlush         time.Duration
	WriterMaxBufferRows int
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

func (l *loader) integer(key string, def, lo, hi int) int {
	raw := l.str(key, "")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		l.errs = append(l.errs, fmt.Errorf("%s must be an integer between %d and %d, got %q", key, lo, hi, raw))
		return def
	}
	return n
}

func (l *loader) brokers(key string) []string {
	b := l.list(key)
	if len(b) == 0 {
		l.errs = append(l.errs, fmt.Errorf("%s is required (comma-separated host:port list)", key))
	}
	return b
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
	c.ClickHouseDSN = l.required("CLICKHOUSE_DSN")
	c.RedisURL = l.str("REDIS_URL", "")
	c.QueryMaxRange = time.Duration(l.integer("QUERY_MAX_RANGE_HOURS", 168, 1, 24*90)) * time.Hour
	c.QueryDefaultRange = time.Duration(l.integer("QUERY_DEFAULT_RANGE_HOURS", 24, 1, 24*90)) * time.Hour
	c.QueryMaxExecution = time.Duration(l.integer("QUERY_MAX_EXECUTION_SECONDS", 10, 1, 300)) * time.Second
	c.QueryMaxRowsToRead = l.integer("QUERY_MAX_ROWS_TO_READ", 500_000_000, 1000, 1<<62)
	c.AlertEvalInterval = l.duration("ALERT_EVAL_INTERVAL", 30*time.Second)
	c.AllowPrivateWebhooks = l.boolean("ALLOW_PRIVATE_WEBHOOKS", false)
	c.SamplingPolicyRefresh = l.duration("SAMPLING_POLICY_REFRESH", 30*time.Second)
	c.AppURL = strings.TrimRight(l.str("APP_URL", ""), "/")
	if c.AppURL != "" {
		if u, err := url.Parse(c.AppURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			l.errs = append(l.errs, errors.New("APP_URL must be an absolute http or https URL"))
		}
	}
	if raw := l.required("MASTER_ENCRYPTION_KEY"); raw != "" {
		key, err := decodeKey(raw)
		switch {
		case err != nil:
			l.errs = append(l.errs, fmt.Errorf("MASTER_ENCRYPTION_KEY: %w", err))
		case len(key) != 32:
			l.errs = append(l.errs, fmt.Errorf("MASTER_ENCRYPTION_KEY must decode to exactly 32 bytes, got %d", len(key)))
		default:
			c.MasterEncryptionKey = key
		}
	}
	if c.QueryDefaultRange > c.QueryMaxRange {
		l.errs = append(l.errs, errors.New("QUERY_DEFAULT_RANGE_HOURS must not exceed QUERY_MAX_RANGE_HOURS"))
	}
	return c, l.err()
}

// LoadIngest reads the configuration for cmd/ingest.
func LoadIngest() (Ingest, error) {
	l := &loader{}
	c := Ingest{
		Common:          l.common(":8081"),
		DatabaseURL:     l.required("DATABASE_URL"),
		RedisURL:        l.required("REDIS_URL"),
		KafkaBrokers:    l.brokers("KAFKA_BROKERS"),
		OTLPHTTPAddr:    l.str("OTLP_HTTP_ADDR", ":4318"),
		OTLPGRPCAddr:    l.str("OTLP_GRPC_ADDR", ":4317"),
		ProduceTimeout:  l.duration("PRODUCE_TIMEOUT", 10*time.Second),
		RedactKeys:      l.list("REDACT_ATTRIBUTE_KEYS"),
		MaskCardNumbers: l.boolean("REDACT_CARD_NUMBERS", true),
	}
	return c, l.err()
}

// LoadProcessor reads the configuration for cmd/processor.
func LoadProcessor() (Processor, error) {
	l := &loader{}
	c := Processor{
		Common:                  l.common(":8082"),
		DatabaseURL:             l.required("DATABASE_URL"),
		ClickHouseDSN:           l.required("CLICKHOUSE_DSN"),
		KafkaBrokers:            l.brokers("KAFKA_BROKERS"),
		ConsumerGroup:           l.str("CONSUMER_GROUP", "spanlens-processor"),
		SamplerMaxTraces:        l.integer("SAMPLER_MAX_TRACES", 200_000, 100, 10_000_000),
		SamplerMaxSpansPerTrace: l.integer("SAMPLER_MAX_SPANS_PER_TRACE", 5_000, 10, 1_000_000),
		SamplerDecisionWait:     time.Duration(l.integer("SAMPLER_DECISION_WAIT_MS", 10_000, 1_000, 120_000)) * time.Millisecond,
		PolicyRefresh:           l.duration("SAMPLING_POLICY_REFRESH", 30*time.Second),
		WriterBatchRows:         l.integer("WRITER_BATCH_ROWS", 50_000, 1, 10_000_000),
		WriterFlush:             time.Duration(l.integer("WRITER_FLUSH_MS", 1_000, 10, 60_000)) * time.Millisecond,
		WriterMaxBufferRows:     l.integer("WRITER_MAX_BUFFER_ROWS", 500_000, 1, 100_000_000),
	}
	if c.WriterMaxBufferRows < c.WriterBatchRows {
		l.errs = append(l.errs, errors.New("WRITER_MAX_BUFFER_ROWS must be at least WRITER_BATCH_ROWS"))
	}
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
