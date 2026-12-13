//go:build integration

package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spanlens/internal/alerts"
	"spanlens/internal/auth"
	"spanlens/internal/config"
	"spanlens/internal/pgstore"
	"spanlens/internal/query"
	"spanlens/internal/telemetry"
	"spanlens/internal/testutil"
)

const origin = "http://localhost:3000"

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	store, err := pgstore.Open(t.Context(), testutil.NewPostgres(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	cfg := config.API{
		JWTSigningKey:   bytes.Repeat([]byte("k"), 32),
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 24 * time.Hour,
		AllowedOrigins:  []string{origin},
		SecureCookies:   false,
		DBQueryTimeout:  5 * time.Second,

		MasterEncryptionKey: bytes.Repeat([]byte("m"), 32),
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cheap := auth.Argon2Params{MemoryKiB: 1024, Iterations: 1, Parallelism: 1, SaltLen: 16, KeyLen: 32}
	srv, err := New(cfg, store, noTelemetry{}, log, telemetry.NewRegistry(), cheap)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler)
	t.Cleanup(ts.Close)
	return ts
}

// client is one browser: a cookie jar plus the current access token.
type client struct {
	t     *testing.T
	base  string
	http  *http.Client
	token string
}

func newClient(t *testing.T, ts *httptest.Server) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: ts.URL, http: &http.Client{Jar: jar}}
}

func (c *client) do(method, path string, body any, out any) int {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(c.t.Context(), method, c.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

type session struct {
	AccessToken string `json:"access_token"`
	Tenant      struct {
		ID string `json:"id"`
	} `json:"tenant"`
	Role string `json:"role"`
}

func (c *client) signup(email string) session {
	c.t.Helper()
	var s session
	if code := c.do("POST", "/api/v1/auth/signup", map[string]string{
		"email": email, "password": "a long enough password", "tenant_name": "Acme",
	}, &s); code != http.StatusCreated {
		c.t.Fatalf("signup: status %d", code)
	}
	c.token = s.AccessToken
	return s
}

type createdKey struct {
	APIKey struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Prefix string `json:"prefix"`
	} `json:"api_key"`
	Secret string `json:"secret"`
}

func TestAuthFlowOverHTTP(t *testing.T) {
	ts := newServer(t)
	c := newClient(t, ts)
	c.signup("owner@example.com")

	// Refresh uses the HttpOnly cookie set at signup.
	c.token = ""
	var s session
	if code := c.do("POST", "/api/v1/auth/refresh", nil, &s); code != 200 || s.AccessToken == "" {
		t.Fatalf("refresh: status %d", code)
	}
	if code := c.do("POST", "/api/v1/auth/logout", nil, nil); code != 204 {
		t.Fatalf("logout: status %d", code)
	}
	if code := c.do("POST", "/api/v1/auth/refresh", nil, nil); code != 401 {
		t.Fatalf("refresh after logout: status %d", code)
	}
}

func TestRefreshRejectsCrossSiteOrigin(t *testing.T) {
	ts := newServer(t)
	c := newClient(t, ts)
	c.signup("owner@example.com")

	req, _ := http.NewRequestWithContext(t.Context(), "POST", ts.URL+"/api/v1/auth/refresh", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site refresh: status %d", resp.StatusCode)
	}
}

func TestAPIKeyLifecycle(t *testing.T) {
	ts := newServer(t)
	owner := newClient(t, ts)
	owner.signup("owner@example.com")

	var ingest, query createdKey
	if code := owner.do("POST", "/api/v1/api-keys", map[string]string{"name": "checkout prod", "kind": "ingest"}, &ingest); code != 201 {
		t.Fatalf("create ingest key: %d", code)
	}
	if !strings.HasPrefix(ingest.Secret, "sl_ingest_"+ingest.APIKey.Prefix+"_") {
		t.Fatalf("secret %q", ingest.Secret)
	}
	if code := owner.do("POST", "/api/v1/api-keys", map[string]string{"name": "grafana", "kind": "query"}, &query); code != 201 {
		t.Fatalf("create query key: %d", code)
	}
	if code := owner.do("POST", "/api/v1/api-keys", map[string]string{"name": "x", "kind": "admin"}, nil); code != 422 {
		t.Fatalf("invalid kind: %d", code)
	}

	var list struct {
		APIKeys []map[string]any `json:"api_keys"`
	}
	if code := owner.do("GET", "/api/v1/api-keys", nil, &list); code != 200 || len(list.APIKeys) != 2 {
		t.Fatalf("list: status %d, %d keys", code, len(list.APIKeys))
	}
	for _, k := range list.APIKeys {
		for field := range k {
			if strings.Contains(field, "secret") || strings.Contains(field, "hash") {
				t.Fatalf("list exposes %q", field)
			}
		}
	}

	// A query key authenticates as a read-only viewer: it can neither manage
	// keys nor be upgraded by anything in the request.
	qc := newClient(t, ts)
	qc.token = query.Secret
	if code := qc.do("GET", "/api/v1/api-keys", nil, nil); code != 403 {
		t.Fatalf("query key managing keys: status %d", code)
	}
	// An ingest key can never be used against the API.
	ic := newClient(t, ts)
	ic.token = ingest.Secret
	if code := ic.do("GET", "/api/v1/api-keys", nil, nil); code != 403 {
		t.Fatalf("ingest key on the API: status %d", code)
	}
	// A key with a valid shape but a wrong secret is rejected.
	bad := newClient(t, ts)
	bad.token = query.Secret[:len(query.Secret)-1] + "0"
	if query.Secret[len(query.Secret)-1] == '0' {
		bad.token = query.Secret[:len(query.Secret)-1] + "1"
	}
	if code := bad.do("GET", "/api/v1/api-keys", nil, nil); code != 401 {
		t.Fatalf("wrong secret: status %d", code)
	}

	if code := owner.do("DELETE", "/api/v1/api-keys/"+query.APIKey.ID, nil, nil); code != 204 {
		t.Fatalf("revoke: status %d", code)
	}
	if code := owner.do("DELETE", "/api/v1/api-keys/"+query.APIKey.ID, nil, nil); code != 404 {
		t.Fatalf("revoke twice: status %d", code)
	}
	if code := qc.do("GET", "/api/v1/api-keys", nil, nil); code != 401 {
		t.Fatalf("revoked query key: status %d", code)
	}
}

func TestTenantIsolation(t *testing.T) {
	ts := newServer(t)
	a := newClient(t, ts)
	a.signup("a@example.com")
	b := newClient(t, ts)
	b.signup("b@example.com")

	var key createdKey
	if code := a.do("POST", "/api/v1/api-keys", map[string]string{"name": "a's key", "kind": "ingest"}, &key); code != 201 {
		t.Fatalf("create: %d", code)
	}
	var list struct {
		APIKeys []map[string]any `json:"api_keys"`
	}
	if code := b.do("GET", "/api/v1/api-keys", nil, &list); code != 200 || len(list.APIKeys) != 0 {
		t.Fatalf("tenant B sees %d keys (status %d)", len(list.APIKeys), code)
	}
	if code := b.do("DELETE", "/api/v1/api-keys/"+key.APIKey.ID, nil, nil); code != 404 {
		t.Fatalf("tenant B revoking tenant A's key: status %d", code)
	}
	if code := a.do("GET", "/api/v1/api-keys", nil, &list); code != 200 || len(list.APIKeys) != 1 || list.APIKeys[0]["revoked_at"] != nil {
		t.Fatalf("tenant A's key was affected: %+v", list.APIKeys)
	}
}

func TestUnauthenticatedRequestsGetProblemJSON(t *testing.T) {
	ts := newServer(t)
	resp, err := http.Get(ts.URL + "/api/v1/api-keys")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var p map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&p)
	if resp.StatusCode != 401 || resp.Header.Get("Content-Type") != "application/problem+json" || p["request_id"] == "" {
		t.Fatalf("status=%d ct=%q body=%v", resp.StatusCode, resp.Header.Get("Content-Type"), p)
	}
}

// noTelemetry stands in for ClickHouse in tests that only exercise the
// control plane. Calling any query method panics, which fails the test loudly.
type noTelemetry struct {
	query.Store
	alerts.Source
}

func (noTelemetry) Ping(context.Context) error { return nil }
