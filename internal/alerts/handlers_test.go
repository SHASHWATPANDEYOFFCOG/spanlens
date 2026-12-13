package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"spanlens/internal/auth"
	"spanlens/internal/chstore"
	"spanlens/internal/pgstore"
	"spanlens/internal/tenancy"
)

// ruleDB is an in-memory alert_rules + alert_states + alert_events table set.
type ruleDB struct {
	pgstore.Querier
	rules   map[uuid.UUID]*pgstore.GetAlertRuleRow
	secrets map[uuid.UUID][]byte
	urls    map[uuid.UUID]string
	events  []pgstore.ListAlertEventsRow
	audits  []string
	resets  int
}

func newRuleDB() *ruleDB {
	return &ruleDB{rules: map[uuid.UUID]*pgstore.GetAlertRuleRow{}, secrets: map[uuid.UUID][]byte{}, urls: map[uuid.UUID]string{}}
}

func (d *ruleDB) InTx(_ context.Context, fn func(q pgstore.Querier) error) error { return fn(d) }

func (d *ruleDB) InsertAudit(_ context.Context, a pgstore.InsertAuditParams) error {
	d.audits = append(d.audits, a.Action)
	if bytes.Contains(a.Metadata, []byte("whsec_")) || bytes.Contains(a.Metadata, []byte("hooks.example.com")) {
		return errors.New("audit metadata contains a secret or webhook URL")
	}
	return nil
}

func (d *ruleDB) CreateAlertRule(_ context.Context, a pgstore.CreateAlertRuleParams) (pgstore.AlertRule, error) {
	id := uuid.New()
	now := time.Now()
	d.rules[id] = &pgstore.GetAlertRuleRow{
		ID: id, TenantID: a.TenantID, Name: a.Name, Kind: a.Kind, Service: a.Service, SpanName: a.SpanName, LogQuery: a.LogQuery,
		Comparator: a.Comparator, Threshold: a.Threshold, WindowS: a.WindowS, ForS: a.ForS, Severity: a.Severity,
		WebhookUrl: a.WebhookUrl, Enabled: a.Enabled, CreatedBy: a.CreatedBy, CreatedAt: now, UpdatedAt: now,
	}
	d.secrets[id], d.urls[id] = a.SecretCiphertext, a.WebhookUrl
	return pgstore.AlertRule{ID: id, Kind: a.Kind, Service: a.Service}, nil
}

func (d *ruleDB) CreateAlertState(_ context.Context, id uuid.UUID) error {
	r := d.rules[id]
	r.State, r.Since = "ok", time.Now()
	return nil
}

func (d *ruleDB) find(id, tenant uuid.UUID) (*pgstore.GetAlertRuleRow, error) {
	r, ok := d.rules[id]
	if !ok || r.TenantID != tenant {
		return nil, pgx.ErrNoRows
	}
	return r, nil
}

func (d *ruleDB) ListAlertRules(_ context.Context, tenant uuid.UUID) ([]pgstore.ListAlertRulesRow, error) {
	out := []pgstore.ListAlertRulesRow{}
	for _, r := range d.rules {
		if r.TenantID == tenant {
			out = append(out, pgstore.ListAlertRulesRow(*r))
		}
	}
	return out, nil
}

func (d *ruleDB) GetAlertRule(_ context.Context, a pgstore.GetAlertRuleParams) (pgstore.GetAlertRuleRow, error) {
	r, err := d.find(a.ID, a.TenantID)
	if err != nil {
		return pgstore.GetAlertRuleRow{}, err
	}
	return *r, nil
}

func (d *ruleDB) GetAlertRuleSecret(_ context.Context, a pgstore.GetAlertRuleSecretParams) (pgstore.GetAlertRuleSecretRow, error) {
	if _, err := d.find(a.ID, a.TenantID); err != nil {
		return pgstore.GetAlertRuleSecretRow{}, err
	}
	return pgstore.GetAlertRuleSecretRow{SecretCiphertext: d.secrets[a.ID], WebhookUrl: d.urls[a.ID]}, nil
}

func (d *ruleDB) UpdateAlertRule(_ context.Context, a pgstore.UpdateAlertRuleParams) (uuid.UUID, error) {
	r, err := d.find(a.ID, a.TenantID)
	if err != nil {
		return uuid.UUID{}, err
	}
	r.Name, r.Kind, r.Service, r.SpanName, r.LogQuery = a.Name, a.Kind, a.Service, a.SpanName, a.LogQuery
	r.Comparator, r.Threshold, r.WindowS, r.ForS, r.Severity, r.Enabled = a.Comparator, a.Threshold, a.WindowS, a.ForS, a.Severity, a.Enabled
	r.WebhookUrl, d.urls[a.ID] = a.WebhookUrl, a.WebhookUrl
	return a.ID, nil
}

func (d *ruleDB) ResetAlertState(_ context.Context, id uuid.UUID) error {
	d.resets++
	d.rules[id].State = "ok"
	return nil
}

func (d *ruleDB) RotateAlertRuleSecret(_ context.Context, a pgstore.RotateAlertRuleSecretParams) (uuid.UUID, error) {
	d.secrets[a.ID] = a.SecretCiphertext
	return a.ID, nil
}

func (d *ruleDB) DeleteAlertRule(_ context.Context, a pgstore.DeleteAlertRuleParams) (pgstore.DeleteAlertRuleRow, error) {
	r, err := d.find(a.ID, a.TenantID)
	if err != nil {
		return pgstore.DeleteAlertRuleRow{}, err
	}
	delete(d.rules, a.ID)
	return pgstore.DeleteAlertRuleRow{ID: r.ID, Name: r.Name}, nil
}

func (d *ruleDB) ListAlertEvents(_ context.Context, a pgstore.ListAlertEventsParams) ([]pgstore.ListAlertEventsRow, error) {
	out := []pgstore.ListAlertEventsRow{}
	for _, e := range d.events {
		if a.RuleID != nil && e.RuleID != *a.RuleID {
			continue
		}
		if a.BeforeAt != nil && !e.At.Before(*a.BeforeAt) {
			continue
		}
		out = append(out, e)
		if len(out) == int(a.RowLimit) {
			break
		}
	}
	return out, nil
}

func (d *ruleDB) ListEventDeliveries(_ context.Context, ids []uuid.UUID) ([]pgstore.ListEventDeliveriesRow, error) {
	code := int32(200)
	return []pgstore.ListEventDeliveriesRow{{ID: uuid.New(), EventID: ids[0], Status: "delivered", Attempts: 1, LastStatusCode: &code}}, nil
}

type noKeys struct{}

func (noKeys) GetAPIKeyByPrefix(context.Context, string) (pgstore.ApiKey, error) {
	return pgstore.ApiKey{}, errors.New("no keys")
}
func (noKeys) TouchAPIKey(context.Context, uuid.UUID) error { return nil }

type apiEnv struct {
	srv    *httptest.Server
	db     *ruleDB
	src    *fakeSource
	box    *Box
	tenant uuid.UUID
	tokens *auth.TokenIssuer
}

func newAPI(t *testing.T) *apiEnv { return newAPIWith(t, false) }

func newAPIWith(t *testing.T, allowPrivate bool) *apiEnv {
	t.Helper()
	tokens, err := auth.NewTokenIssuer(bytes.Repeat([]byte("k"), 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := NewBox(bytes.Repeat([]byte{3}, 32))
	db, src := newRuleDB(), &fakeSource{}
	h := NewHandlers(db, src, box, tenancy.NewAuthenticator(tokens, noKeys{}, discard), Config{AllowPrivate: allowPrivate}, discard)
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &apiEnv{srv: srv, db: db, src: src, box: box, tenant: uuid.New(), tokens: tokens}
}

func (e *apiEnv) do(t *testing.T, role auth.Role, method, path, body string) (int, map[string]any) {
	t.Helper()
	tok, _, err := e.tokens.Issue(uuid.New(), e.tenant, role)
	if err != nil {
		t.Fatal(err)
	}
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
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

const ruleJSON = `{"name":"checkout p95","kind":"p95_latency","service":"checkout","comparator":"gt","threshold":800,
	"window_s":300,"for_s":300,"severity":"warning","webhook_url":"https://hooks.example.com/services/T0/secret","enabled":true}`

func TestRuleLifecycle(t *testing.T) {
	e := newAPI(t)
	code, body := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules", ruleJSON)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	secret, _ := body["secret"].(string)
	rule := body["alert_rule"].(map[string]any)
	id := rule["id"].(string)
	if !strings.HasPrefix(secret, SecretPrefix) {
		t.Fatalf("secret = %q", secret)
	}
	if rule["webhook_url"] != "https://hooks.example.com/…" {
		t.Fatalf("webhook URL not masked: %v", rule["webhook_url"])
	}
	stored, _ := e.box.Open(e.db.secrets[uuid.MustParse(id)], e.tenant[:])
	if string(stored) != secret {
		t.Fatal("stored ciphertext does not open to the returned secret")
	}

	// Reading never returns the secret.
	_, got := e.do(t, auth.RoleDeveloper, "GET", "/api/v1/alert-rules/"+id, "")
	if raw, _ := json.Marshal(got); bytes.Contains(raw, []byte("whsec_")) || bytes.Contains(raw, []byte("/services/T0/secret")) {
		t.Fatalf("GET leaked the secret or full URL: %s", raw)
	}
	code, list := e.do(t, auth.RoleDeveloper, "GET", "/api/v1/alert-rules", "")
	if code != http.StatusOK || len(list["alert_rules"].([]any)) != 1 {
		t.Fatalf("list = %d %v", code, list)
	}

	// A rename keeps state; a threshold change resets it. The URL is kept.
	if code, b := e.do(t, auth.RoleDeveloper, "PATCH", "/api/v1/alert-rules/"+id, `{"name":"renamed"}`); code != http.StatusOK {
		t.Fatalf("patch = %d %v", code, b)
	}
	if e.db.resets != 0 || e.db.urls[uuid.MustParse(id)] != "https://hooks.example.com/services/T0/secret" {
		t.Fatalf("rename reset state (%d) or lost the URL", e.db.resets)
	}
	if code, _ := e.do(t, auth.RoleDeveloper, "PATCH", "/api/v1/alert-rules/"+id, `{"threshold":900}`); code != http.StatusOK || e.db.resets != 1 {
		t.Fatalf("threshold change: %d, resets %d", code, e.db.resets)
	}
	// Rotation returns a new secret once.
	code, rot := e.do(t, auth.RoleDeveloper, "PATCH", "/api/v1/alert-rules/"+id, `{"rotate_secret":true}`)
	if code != http.StatusOK || rot["secret"] == secret || !strings.HasPrefix(rot["secret"].(string), SecretPrefix) {
		t.Fatalf("rotate = %d %v", code, rot)
	}
	// Invalid edits are rejected with field errors.
	if code, _ := e.do(t, auth.RoleDeveloper, "PATCH", "/api/v1/alert-rules/"+id, `{"webhook_url":"https://169.254.169.254/latest"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("metadata URL accepted: %d", code)
	}

	if code, _ := e.do(t, auth.RoleDeveloper, "DELETE", "/api/v1/alert-rules/"+id, ""); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code, _ := e.do(t, auth.RoleDeveloper, "GET", "/api/v1/alert-rules/"+id, ""); code != http.StatusNotFound {
		t.Fatalf("get after delete = %d", code)
	}
	want := []string{"alert_rule.create", "alert_rule.update", "alert_rule.update", "alert_rule.update", "alert_rule.delete"}
	if strings.Join(e.db.audits, ",") != strings.Join(want, ",") {
		t.Fatalf("audits = %v", e.db.audits)
	}
}

func TestRuleValidationAndRoles(t *testing.T) {
	e := newAPI(t)
	code, body := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules",
		strings.Replace(ruleJSON, "https://hooks.example.com/services/T0/secret", "http://10.0.0.5/hook", 1))
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("private http webhook: %d %v", code, body)
	}
	if code, _ := e.do(t, auth.RoleViewer, "POST", "/api/v1/alert-rules", ruleJSON); code != http.StatusForbidden {
		t.Fatalf("viewer created a rule: %d", code)
	}
	if code, _ := e.do(t, auth.RoleViewer, "GET", "/api/v1/alert-events", ""); code != http.StatusOK {
		t.Fatalf("viewer could not read events: %d", code)
	}
	if code, _ := e.do(t, auth.RoleDeveloper, "GET", "/api/v1/alert-rules/not-a-uuid", ""); code != http.StatusNotFound {
		t.Fatalf("bad id: %d", code)
	}
}

func TestRuleIsTenantScoped(t *testing.T) {
	e := newAPI(t)
	_, body := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules", ruleJSON)
	id := body["alert_rule"].(map[string]any)["id"].(string)
	e.tenant = uuid.New() // another workspace
	for _, m := range []string{"GET", "DELETE"} {
		if code, _ := e.do(t, auth.RoleAdmin, m, "/api/v1/alert-rules/"+id, ""); code != http.StatusNotFound {
			t.Fatalf("%s across tenants = %d", m, code)
		}
	}
	if code, _ := e.do(t, auth.RoleAdmin, "PATCH", "/api/v1/alert-rules/"+id, `{"name":"x"}`); code != http.StatusNotFound {
		t.Fatalf("PATCH across tenants = %d", code)
	}
}

func TestTestEndpoint(t *testing.T) {
	// A local receiver, so the test never touches the network; private
	// addresses are allowed only in this environment.
	rc := &receiver{status: http.StatusAccepted}
	hook := httptest.NewServer(rc)
	defer hook.Close()
	e := newAPIWith(t, true)
	_, body := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules",
		strings.Replace(ruleJSON, "https://hooks.example.com/services/T0/secret", hook.URL+"/hook", 1))
	id := body["alert_rule"].(map[string]any)["id"].(string)
	secret := body["secret"].(string)
	e.src.value, e.src.ok = 950, true
	code, res := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules/"+id+"/test", "")
	if code != http.StatusOK || res["breached"] != true || res["value"] != 950.0 {
		t.Fatalf("test = %d %v", code, res)
	}
	n := res["notification"].(map[string]any)
	if n["type"] != TypeTest || len(n["data"].(map[string]any)["example_trace_ids"].([]any)) != 1 {
		t.Fatalf("notification = %v", n)
	}
	code, res = e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules/"+id+"/test?send=true", "")
	if d := res["delivery"].(map[string]any); code != http.StatusOK || d["ok"] != true || d["status_code"] != 202.0 {
		t.Fatalf("send = %d %v", code, res)
	}
	rc.mu.Lock()
	h, b := rc.got[0], rc.bodies[0]
	rc.mu.Unlock()
	if !Verify(secret, h.Get("webhook-id"), h.Get("webhook-timestamp"), h.Get("webhook-signature"), b, time.Now(), time.Minute) {
		t.Fatal("test notification does not verify with the rule's secret")
	}
	rc.status = http.StatusInternalServerError
	code, res = e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules/"+id+"/test?send=true", "")
	if d := res["delivery"].(map[string]any); code != http.StatusOK || d["ok"] != false || d["error"] != "HTTP 500" {
		t.Fatalf("failing receiver = %d %v", code, res)
	}
	e.src.err = chstore.ErrUnavailable
	if code, _ := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules/"+id+"/test", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("storage down = %d", code)
	}
	e.src.err = chstore.ErrQueryLimit
	if code, _ := e.do(t, auth.RoleDeveloper, "POST", "/api/v1/alert-rules/"+id+"/test", ""); code != http.StatusUnprocessableEntity {
		t.Fatalf("query limit = %d", code)
	}
}

func TestEventsPaging(t *testing.T) {
	e := newAPI(t)
	rule := uuid.New()
	v := 950.0
	for i := 0; i < 3; i++ {
		e.db.events = append(e.db.events, pgstore.ListAlertEventsRow{
			ID: uuid.New(), RuleID: rule, RuleName: "r", FromState: "ok", ToState: "firing", Value: &v,
			ExampleTraceIds: []string{}, At: t0.Add(-time.Duration(i) * time.Minute),
		})
	}
	code, page := e.do(t, auth.RoleViewer, "GET", "/api/v1/alert-events?limit=2&rule_id="+rule.String(), "")
	if code != http.StatusOK || len(page["alert_events"].([]any)) != 2 || page["next_cursor"] == nil {
		t.Fatalf("page 1 = %d %v", code, page)
	}
	first := page["alert_events"].([]any)[0].(map[string]any)
	if len(first["deliveries"].([]any)) != 1 {
		t.Fatalf("deliveries missing: %v", first)
	}
	code, page = e.do(t, auth.RoleViewer, "GET", "/api/v1/alert-events?limit=2&cursor="+page["next_cursor"].(string), "")
	if code != http.StatusOK || len(page["alert_events"].([]any)) != 1 || page["next_cursor"] != nil {
		t.Fatalf("page 2 = %d %v", code, page)
	}
	for _, bad := range []string{"cursor=zzz", "limit=0", "rule_id=x"} {
		if code, _ := e.do(t, auth.RoleViewer, "GET", "/api/v1/alert-events?"+bad, ""); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", bad, code)
		}
	}
}
