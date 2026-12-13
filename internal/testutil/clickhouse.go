//go:build integration

package testutil

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/ClickHouse/clickhouse-go/v2" // database/sql driver "clickhouse" for goose
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go/modules/clickhouse"
)

// ClickHouseImage matches deploy/compose.
const ClickHouseImage = "clickhouse/clickhouse-server:26.9.54.4"

var (
	chOnce sync.Once
	chURL  string
	chErr  error
)

// clickhouseServer returns an admin DSN. SPANLENS_TEST_CLICKHOUSE_DSN wins
// (CI service container, or a VM); otherwise one container per process.
func clickhouseServer() (string, error) {
	chOnce.Do(func() {
		if u := os.Getenv("SPANLENS_TEST_CLICKHOUSE_DSN"); u != "" {
			chURL = u
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		c, err := clickhouse.Run(ctx, ClickHouseImage,
			clickhouse.WithUsername("spanlens"),
			clickhouse.WithPassword("test-only"),
			clickhouse.WithDatabase("default"),
		)
		if err != nil {
			chErr = fmt.Errorf("start clickhouse container: %w", err)
			return
		}
		chURL, chErr = c.ConnectionString(ctx)
	})
	return chURL, chErr
}

// NewClickHouse creates an empty database with all ClickHouse migrations
// applied and returns its DSN. The database is dropped when the test ends.
func NewClickHouse(t *testing.T) string {
	t.Helper()
	admin, err := clickhouseServer()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	adminDB, err := sql.Open("clickhouse", admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })

	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "spanlens_test_" + hex.EncodeToString(b[:])
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name+" SYNC")
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	dsn := u.String()

	db, err := sql.Open("clickhouse", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	provider, err := goose.NewProvider(goose.DialectClickHouse, db, os.DirFS(filepath.Join(RepoRoot(t), "db", "clickhouse", "migrations")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("apply clickhouse migrations: %v", err)
	}
	return dsn
}
