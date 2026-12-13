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
	t.Setenv("CLICKHOUSE_DSN", "clickhouse://localhost:9000/spanlens")
	t.Setenv("MASTER_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("m", 32))))
	t.Setenv("QUERY_MAX_RANGE_HOURS", "72")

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
	if c.QueryMaxRange != 72*time.Hour || c.QueryDefaultRange != 24*time.Hour || len(c.MasterEncryptionKey) != 32 {
		t.Fatalf("query config = %+v", c)
	}
}

func TestLoadIngestAndProcessor(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/spanlens")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("KAFKA_BROKERS", "a:9092, b:9092")
	t.Setenv("CLICKHOUSE_DSN", "clickhouse://localhost:9000/spanlens")
	in, err := LoadIngest()
	if err != nil || len(in.KafkaBrokers) != 2 || in.OTLPGRPCAddr != ":4317" || !in.MaskCardNumbers {
		t.Fatalf("ingest %+v %v", in, err)
	}
	t.Setenv("WRITER_BATCH_ROWS", "1000")
	t.Setenv("WRITER_MAX_BUFFER_ROWS", "10")
	t.Setenv("SAMPLER_DECISION_WAIT_MS", "50")
	_, err = LoadProcessor()
	for _, want := range []string{"WRITER_MAX_BUFFER_ROWS", "SAMPLER_DECISION_WAIT_MS"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v does not mention %s", err, want)
		}
	}
	t.Setenv("KAFKA_BROKERS", "")
	if _, err := LoadIngest(); err == nil || !strings.Contains(err.Error(), "KAFKA_BROKERS") {
		t.Errorf("missing brokers: %v", err)
	}
}

func TestLoadAPIRejectsBadValues(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/spanlens")
	t.Setenv("JWT_SIGNING_KEY", base64.StdEncoding.EncodeToString([]byte("too-short")))
	t.Setenv("ACCESS_TOKEN_TTL", "2h")
	t.Setenv("SECURE_COOKIES", "maybe")
	t.Setenv("MASTER_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString([]byte("short")))
	_, err := LoadAPI()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"at least 32 bytes", "ACCESS_TOKEN_TTL", "SECURE_COOKIES", "exactly 32 bytes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}
