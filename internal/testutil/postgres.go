//go:build integration

// Package testutil provides real databases for integration tests. Spanlens
// tests storage against the real system, never against mocks.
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

	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for goose
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// PostgresImage matches deploy/compose.
const PostgresImage = "postgres:18.7-alpine"

var (
	serverOnce sync.Once
	serverURL  string
	serverErr  error
)

// postgresServer returns an admin URL for a PostgreSQL server. It uses
// SPANLENS_TEST_DATABASE_URL when set (for machines without Docker) and
// otherwise starts one container per test process. testcontainers' reaper
// removes the container when the process exits.
func postgresServer() (string, error) {
	serverOnce.Do(func() {
		if u := os.Getenv("SPANLENS_TEST_DATABASE_URL"); u != "" {
			serverURL = u
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		c, err := postgres.Run(ctx, PostgresImage,
			postgres.WithDatabase("postgres"),
			postgres.WithUsername("postgres"),
			postgres.WithPassword("postgres"),
			postgres.BasicWaitStrategies(),
		)
		if err != nil {
			serverErr = fmt.Errorf("start postgres container: %w", err)
			return
		}
		serverURL, serverErr = c.ConnectionString(ctx, "sslmode=disable")
	})
	return serverURL, serverErr
}

// NewPostgres creates an empty database with all migrations applied and
// returns its URL. Each call gets its own database, so tests do not share
// state; it is dropped when the test ends.
func NewPostgres(t *testing.T) string {
	t.Helper()
	admin, err := postgresServer()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	adminDB, err := sql.Open("pgx", admin)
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
		_, _ = adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	dbURL := u.String()

	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS(filepath.Join(RepoRoot(t), "db", "postgres", "migrations")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return dbURL
}

// RepoRoot finds the directory holding go.mod.
func RepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
