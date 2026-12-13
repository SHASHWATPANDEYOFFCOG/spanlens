package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/pgstore"
	"spanlens/internal/tenancy"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// memStore holds one tenant's settings rows.
type memStore struct {
	pgstore.Querier
	tenant    uuid.UUID
	retention pgstore.RetentionPolicy
	sampling  pgstore.SamplingPolicy
	quota     pgstore.Quota
	audits    []string
}

func (m *memStore) InTx(_ context.Context, fn func(q pgstore.Querier) error) error { return fn(m) }

func (m *memStore) InsertAudit(_ context.Context, a pgstore.InsertAuditParams) error {
	m.audits = append(m.audits, a.Action)
	return nil
}

func (m *memStore) check(t uuid.UUID) error {
	if t != m.tenant {
		return errors.New("wrong tenant")
	}
	return nil
}

func (m *memStore) GetRetentionPolicy(_ context.Context, t uuid.UUID) (pgstore.RetentionPolicy, error) {
	return m.retention, m.check(t)
}

func (m *memStore) UpdateRetentionPolicy(_ context.Context, a pgstore.UpdateRetentionPolicyParams) (pgstore.RetentionPolicy, error) {
	m.retention.TracesDays, m.retention.LogsDays = a.TracesDays, a.LogsDays
	return m.retention, m.check(a.TenantID)
}

func (m *memStore) GetSamplingPolicy(_ context.Context, t uuid.UUID) (pgstore.SamplingPolicy, error) {
	return m.sampling, m.check(t)
}

func (m *memStore) UpsertSamplingPolicy(_ context.Context, a pgstore.UpsertSamplingPolicyParams) (pgstore.SamplingPolicy, error) {
	m.sampling.SlowThresholdMs, m.sampling.BaseRate, m.sampling.DecisionWaitMs = a.SlowThresholdMs, a.BaseRate, a.DecisionWaitMs
	return m.sampling, m.check(a.TenantID)
}

func (m *memStore) GetQuota(_ context.Context, t uuid.UUID) (pgstore.Quota, error) {
	return m.quota, m.check(t)
}

func (m *memStore) UpdateQuota(_ context.Context, a pgstore.UpdateQuotaParams) (pgstore.Quota, error) {
	m.quota.SpansPerSec, m.quota.LogsPerSec, m.quota.MaxPayloadBytes = a.SpansPerSec, a.LogsPerSec, a.MaxPayloadBytes
	return m.quota, m.check(a.TenantID)
}

func (m *memStore) ListMembers(_ context.Context, t uuid.UUID) ([]pgstore.ListMembersRow, error) {
	return []pgstore.ListMembersRow{{ID: uuid.New(), Email: "owner@example.com", Role: "owner", CreatedAt: time.Now()}}, m.check(t)
}

type noKeys struct{}

func (noKeys) GetAPIKeyByPrefix(context.Context, string) (pgstore.ApiKey, error) {
	return pgstore.ApiKey{}, errors.New("no keys")
}
func (noKeys) TouchAPIKey(context.Context, uuid.UUID) error { return nil }

type env struct {
	srv    *httptest.Server
	store  *memStore
	tokens *auth.TokenIssuer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	tokens, err := auth.NewTokenIssuer(bytes.Repeat([]byte("k"), 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	tenant := uuid.New()
	st := &memStore{
		tenant:    tenant,
		retention: pgstore.RetentionPolicy{TenantID: tenant, TracesDays: 7, LogsDays: 7},
		sampling:  pgstore.SamplingPolicy{TenantID: tenant, KeepErrors: true, SlowThresholdMs: []byte(`{"checkout":800}`), BaseRate: 0.1, DecisionWaitMs: 10000},
		quota:     pgstore.Quota{TenantID: tenant, SpansPerSec: 5000, LogsPerSec: 5000, MaxPayloadBytes: 4 << 20},
	}
	mux := http.NewServeMux()
	New(st, tenancy.NewAuthenticator(tokens, noKeys{}, discard), Propagation{Quotas: 30 * time.Second, Sampling: 30 * time.Second}, discard).Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{srv: srv, store: st, tokens: tokens}
}

func (e *env) do(t *testing.T, role auth.Role, method, path, body string) (int, map[string]any) {
	t.Helper()
	tok, _, _ := e.tokens.Issue(uuid.New(), e.store.tenant, role)
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRetention(t *testing.T) {
	e := newEnv(t)
	if code, b := e.do(t, auth.RoleAdmin, "GET", "/api/v1/settings/retention", ""); code != 200 || b["traces_days"] != 7.0 {
		t.Fatalf("get = %d %v", code, b)
	}
	if code, b := e.do(t, auth.RoleAdmin, "PUT", "/api/v1/settings/retention", `{"traces_days":3,"logs_days":14}`); code != 200 || b["logs_days"] != 14.0 {
		t.Fatalf("put = %d %v", code, b)
	}
	if code, _ := e.do(t, auth.RoleAdmin, "PUT", "/api/v1/settings/retention", `{"traces_days":0,"logs_days":400}`); code != 422 {
		t.Fatalf("out of range = %d", code)
	}
	if code, _ := e.do(t, auth.RoleDeveloper, "GET", "/api/v1/settings/retention", ""); code != 403 {
		t.Fatalf("developer read settings: %d", code)
	}
}

func TestSampling(t *testing.T) {
	e := newEnv(t)
	code, b := e.do(t, auth.RoleAdmin, "GET", "/api/v1/settings/sampling", "")
	if code != 200 || b["keep_errors"] != true || b["slow_threshold_ms"].(map[string]any)["checkout"] != 800.0 || b["applies_within_s"] != 30.0 {
		t.Fatalf("get = %d %v", code, b)
	}
	code, b = e.do(t, auth.RoleAdmin, "PUT", "/api/v1/settings/sampling", `{"slow_threshold_ms":{"inventory":250},"base_rate":0.05,"decision_wait_ms":15000}`)
	if code != 200 || b["base_rate"] != 0.05 || b["slow_threshold_ms"].(map[string]any)["inventory"] != 250.0 {
		t.Fatalf("put = %d %v", code, b)
	}
	for _, bad := range []string{
		`{"slow_threshold_ms":{},"base_rate":1.5,"decision_wait_ms":15000}`,
		`{"slow_threshold_ms":{},"base_rate":0.1,"decision_wait_ms":10}`,
		`{"slow_threshold_ms":{"x":0},"base_rate":0.1,"decision_wait_ms":10000}`,
		`{"slow_threshold_ms":{"":10},"base_rate":0.1,"decision_wait_ms":10000}`,
		`{"keep_errors":false,"base_rate":0.1,"decision_wait_ms":10000}`,
	} {
		if code, _ := e.do(t, auth.RoleAdmin, "PUT", "/api/v1/settings/sampling", bad); code != 422 && code != 400 {
			t.Errorf("%s = %d", bad, code)
		}
	}
}

func TestQuotasOwnerOnly(t *testing.T) {
	e := newEnv(t)
	code, b := e.do(t, auth.RoleAdmin, "GET", "/api/v1/settings/quotas", "")
	if code != 200 || b["editable"] != false || b["spans_per_sec"] != 5000.0 {
		t.Fatalf("admin get = %d %v", code, b)
	}
	body := `{"spans_per_sec":200,"logs_per_sec":300,"max_payload_bytes":1048576}`
	if code, _ := e.do(t, auth.RoleAdmin, "PUT", "/api/v1/settings/quotas", body); code != 403 {
		t.Fatalf("admin changed quotas: %d", code)
	}
	code, b = e.do(t, auth.RoleOwner, "PUT", "/api/v1/settings/quotas", body)
	if code != 200 || b["editable"] != true || b["logs_per_sec"] != 300.0 {
		t.Fatalf("owner put = %d %v", code, b)
	}
	if code, _ := e.do(t, auth.RoleOwner, "PUT", "/api/v1/settings/quotas", `{"spans_per_sec":0,"logs_per_sec":1,"max_payload_bytes":10}`); code != 422 {
		t.Fatalf("invalid quotas = %d", code)
	}
	want := "settings.quotas"
	if len(e.store.audits) != 1 || e.store.audits[0] != want {
		t.Fatalf("audits = %v", e.store.audits)
	}
}

func TestMembers(t *testing.T) {
	e := newEnv(t)
	code, b := e.do(t, auth.RoleAdmin, "GET", "/api/v1/members", "")
	if code != 200 || len(b["members"].([]any)) != 1 {
		t.Fatalf("members = %d %v", code, b)
	}
	if code, _ := e.do(t, auth.RoleViewer, "GET", "/api/v1/members", ""); code != 403 {
		t.Fatalf("viewer listed members: %d", code)
	}
}
