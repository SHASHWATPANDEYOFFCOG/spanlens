package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"spanlens/internal/chstore"
	"spanlens/internal/pgstore"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// memStore is an in-memory control plane holding one rule. It embeds
// pgstore.Querier so it satisfies the interface; calling a method it does
// not override panics, which fails the test loudly.
type memStore struct {
	pgstore.Querier
	mu         sync.Mutex
	rule       pgstore.ListEnabledAlertRulesRow
	url        string
	ciphertext []byte
	events     []pgstore.InsertAlertEventParams
	deliveries map[uuid.UUID]*delivery
}

type delivery struct {
	payload  []byte
	status   string
	attempts int
	next     time.Time
}

func (m *memStore) InTx(_ context.Context, fn func(q pgstore.Querier) error) error { return fn(m) }

func (m *memStore) ListEnabledAlertRules(context.Context) ([]pgstore.ListEnabledAlertRulesRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return []pgstore.ListEnabledAlertRulesRow{m.rule}, nil
}

func (m *memStore) RecordAlertEvaluation(_ context.Context, a pgstore.RecordAlertEvaluationParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rule.State, m.rule.Since, m.rule.ClearSince = a.State, a.Since, a.ClearSince
	return nil
}

func (m *memStore) InsertAlertEvent(_ context.Context, a pgstore.InsertAlertEventParams) (uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, a)
	return uuid.New(), nil
}

func (m *memStore) InsertNotificationDelivery(_ context.Context, a pgstore.InsertNotificationDeliveryParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliveries[a.ID] = &delivery{payload: a.Payload, status: "pending"}
	return nil
}

func (m *memStore) ListDueDeliveries(_ context.Context, limit int32) ([]pgstore.ListDueDeliveriesRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pgstore.ListDueDeliveriesRow
	for id, d := range m.deliveries {
		if d.status == "pending" && !d.next.After(clock) {
			out = append(out, pgstore.ListDueDeliveriesRow{ID: id, Payload: d.payload, Attempts: int16(d.attempts),
				WebhookUrl: m.url, SecretCiphertext: m.ciphertext, TenantID: m.rule.TenantID})
		}
	}
	return out, nil
}

func (m *memStore) MarkDeliveryDelivered(_ context.Context, a pgstore.MarkDeliveryDeliveredParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deliveries[a.ID]
	d.status, d.attempts = "delivered", d.attempts+1
	return nil
}

func (m *memStore) MarkDeliveryRetry(_ context.Context, a pgstore.MarkDeliveryRetryParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deliveries[a.ID]
	d.attempts, d.next = d.attempts+1, a.NextAttemptAt
	return nil
}

func (m *memStore) MarkDeliveryFailed(_ context.Context, a pgstore.MarkDeliveryFailedParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deliveries[a.ID]
	d.status, d.attempts = "failed", d.attempts+1
	return nil
}

// fakeSource returns a scripted value.
type fakeSource struct {
	value float64
	ok    bool
	err   error
	q     chstore.AlertQuery
}

func (f *fakeSource) AlertValue(_ context.Context, q chstore.AlertQuery) (float64, bool, error) {
	f.q = q
	return f.value, f.ok, f.err
}

func (f *fakeSource) AlertExamples(context.Context, chstore.AlertQuery, float64) ([]string, error) {
	return []string{"4bf92f3577b34da6a3ce929d0e0e4736"}, nil
}

// clock is the evaluator's "now"; tests advance it.
var clock time.Time

type receiver struct {
	mu     sync.Mutex
	status int
	got    []http.Header
	bodies [][]byte
}

func (rc *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	rc.got = append(rc.got, r.Header.Clone())
	rc.bodies = append(rc.bodies, b)
	w.WriteHeader(rc.status)
}

func setup(t *testing.T, status int) (*Evaluator, *memStore, *fakeSource, *receiver, string) {
	t.Helper()
	clock = t0
	rc := &receiver{status: status}
	srv := httptest.NewServer(rc)
	t.Cleanup(srv.Close)
	box, err := NewBox(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	tenant := uuid.New()
	secret, _ := GenerateSecret()
	sealed, _ := box.Seal([]byte(secret), tenant[:])
	st := &memStore{
		rule: pgstore.ListEnabledAlertRulesRow{
			ID: uuid.New(), TenantID: tenant, Name: "checkout p95", Kind: "p95_latency", Service: "checkout",
			Comparator: "gt", Threshold: 800, WindowS: 300, ForS: 60, Severity: "warning", State: "ok", Since: t0.Add(-time.Hour),
		},
		url: srv.URL + "/hook", ciphertext: sealed, deliveries: map[uuid.UUID]*delivery{},
	}
	src := &fakeSource{}
	e := NewEvaluator(st, src, nil, box, Config{AllowPrivate: true, AppURL: "https://spanlens.example"}, discard, nil)
	e.now = func() time.Time { return clock }
	return e, st, src, rc, secret
}

func TestEvaluatorFiresNotifiesAndResolves(t *testing.T) {
	e, st, src, rc, secret := setup(t, http.StatusOK)
	ctx := context.Background()
	tick := func(value float64, ok bool) {
		t.Helper()
		src.value, src.ok = value, ok
		if err := e.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(30 * time.Second)
	}

	tick(500, true) // under the threshold
	if st.rule.State != "ok" || len(st.events) != 0 {
		t.Fatalf("state %s, %d events", st.rule.State, len(st.events))
	}
	if src.q.Start != t0.Add(-5*time.Minute) || src.q.Service != "checkout" {
		t.Fatalf("measured %+v", src.q)
	}
	tick(950, true) // breach: pending
	tick(950, true) // 30 s into for_s=60: still pending
	tick(950, true) // 60 s: firing
	if st.rule.State != "firing" {
		t.Fatalf("state = %s, want firing", st.rule.State)
	}
	tick(0, false) // no traffic counts as clear; clear clock starts
	for i := 0; i < 10; i++ {
		tick(500, true)
	}
	if st.rule.State != "ok" {
		t.Fatalf("state = %s, want ok after a full clear window", st.rule.State)
	}

	var trans []string
	for _, ev := range st.events {
		trans = append(trans, ev.FromState+">"+ev.ToState)
	}
	want := []string{"ok>pending", "pending>firing", "firing>ok"}
	if len(trans) != len(want) {
		t.Fatalf("transitions = %v, want %v", trans, want)
	}
	for i := range want {
		if trans[i] != want[i] {
			t.Fatalf("transitions = %v, want %v", trans, want)
		}
	}
	if len(st.events[1].ExampleTraceIds) != 1 || len(st.events[2].ExampleTraceIds) != 0 {
		t.Fatalf("examples: firing %v, resolved %v", st.events[1].ExampleTraceIds, st.events[2].ExampleTraceIds)
	}

	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.bodies) != 3 {
		t.Fatalf("receiver got %d notifications, want 3", len(rc.bodies))
	}
	for i, h := range rc.got {
		if !Verify(secret, h.Get("webhook-id"), h.Get("webhook-timestamp"), h.Get("webhook-signature"), rc.bodies[i], clock, time.Hour) {
			t.Fatalf("notification %d does not verify", i)
		}
	}
	var n Notification
	if err := json.Unmarshal(rc.bodies[1], &n); err != nil {
		t.Fatal(err)
	}
	if n.Type != TypeStateChanged || n.Data.ToState != StateFiring || n.Data.Value == nil || *n.Data.Value != 950 ||
		len(n.Data.TraceURLs) != 1 || n.Data.TraceURLs[0] != "https://spanlens.example/traces/4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("firing notification = %+v", n)
	}
}

func TestEvaluatorRetriesThenFails(t *testing.T) {
	e, st, src, rc, _ := setup(t, http.StatusInternalServerError)
	st.rule.ForS = 0
	src.value, src.ok = 950, true
	ctx := context.Background()
	if err := e.Tick(ctx); err != nil { // fires and attempts delivery once
		t.Fatal(err)
	}
	var id uuid.UUID
	for k := range st.deliveries {
		id = k
	}
	d := st.deliveries[id]
	if d.status != "pending" || d.attempts != 1 || !d.next.Equal(clock.Add(30*time.Second)) {
		t.Fatalf("after first failure: %+v", d)
	}
	// Advance past each retry until the schedule is exhausted.
	for i := 0; i < 20 && d.status == "pending"; i++ {
		clock = d.next
		if err := e.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if d.status != "failed" || d.attempts != MaxAttempts {
		t.Fatalf("final: %+v, want failed after %d attempts", d, MaxAttempts)
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	ids := map[string]bool{}
	for _, h := range rc.got {
		ids[h.Get("webhook-id")] = true
	}
	if len(rc.got) != MaxAttempts || len(ids) != 1 {
		t.Fatalf("%d sends with %d distinct ids; retries must reuse one webhook-id", len(rc.got), len(ids))
	}
}

func TestEvaluatorKeepsStateOnMeasureError(t *testing.T) {
	e, st, src, _, _ := setup(t, http.StatusOK)
	st.rule.State = "firing"
	src.err = errors.New("clickhouse down")
	if err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st.rule.State != "firing" || len(st.events) != 0 {
		t.Fatalf("a failed measurement changed state: %s, %d events", st.rule.State, len(st.events))
	}
}

// fakeLease records leader handling.
type fakeLease struct{ alive error }

func (l *fakeLease) Alive(context.Context) error { return l.alive }
func (l *fakeLease) Release(context.Context)     {}

func TestRoundOnlyLeaderEvaluates(t *testing.T) {
	e, st, src, _, _ := setup(t, http.StatusOK)
	st.rule.ForS = 0
	src.value, src.ok = 950, true
	e.lead = func(context.Context) (Lease, error) { return nil, nil } // someone else leads
	if l := e.round(context.Background(), nil); l != nil || len(st.events) != 0 {
		t.Fatal("a follower evaluated")
	}
	lease := &fakeLease{}
	e.lead = func(context.Context) (Lease, error) { return lease, nil }
	if l := e.round(context.Background(), nil); l != lease || len(st.events) != 1 {
		t.Fatalf("leader did not evaluate: lease %v, %d events", l, len(st.events))
	}
	// The lock connection dies: step down and try again; here the lock is
	// now held elsewhere, so nothing is evaluated.
	lease.alive = errors.New("connection reset")
	e.lead = func(context.Context) (Lease, error) { return nil, nil }
	if l := e.round(context.Background(), lease); l != nil {
		t.Fatal("kept leading after the lock connection died")
	}
}
