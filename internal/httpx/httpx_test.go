package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

type payload struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

func decode(t *testing.T, body, contentType string) *Problem {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	var p payload
	return DecodeJSON(httptest.NewRecorder(), r, &p)
}

func TestDecodeJSON(t *testing.T) {
	tests := []struct {
		name, body, ct string
		wantStatus     int // 0 means success
	}{
		{"valid", `{"name":"a","n":1}`, "application/json", 0},
		{"valid with charset", `{"name":"a"}`, "application/json; charset=utf-8", 0},
		{"no content type", `{"name":"a"}`, "", 0},
		{"empty", ``, "application/json", 400},
		{"syntax", `{"name":`, "application/json", 400},
		{"unknown field", `{"nme":"a"}`, "application/json", 400},
		{"wrong type", `{"n":"x"}`, "application/json", 422},
		{"two objects", `{"n":1}{"n":2}`, "application/json", 400},
		{"form", `name=a`, "application/x-www-form-urlencoded", 415},
		{"too large", `{"name":"` + strings.Repeat("a", MaxJSONBody) + `"}`, "application/json", 413},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := decode(t, tt.body, tt.ct)
			switch {
			case tt.wantStatus == 0 && p != nil:
				t.Fatalf("unexpected problem %+v", p)
			case tt.wantStatus != 0 && (p == nil || p.Status != tt.wantStatus):
				t.Fatalf("got %+v, want status %d", p, tt.wantStatus)
			}
		})
	}
}

func TestHandleRendersProblemsAndHidesInternalErrors(t *testing.T) {
	h := Chain(Handle(discard, func(w http.ResponseWriter, r *http.Request) error {
		if r.URL.Path == "/problem" {
			return NotFound("no such thing")
		}
		return errors.New("pq: password authentication failed for user secret_admin")
	}), RequestID)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/problem", nil))
	if rec.Code != 404 || rec.Header().Get("Content-Type") != ProblemContentType {
		t.Fatalf("code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var p Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Type != "/problems/not-found" || p.Instance != "/problem" || p.RequestID == "" || p.RequestID != rec.Header().Get(RequestIDHeader) {
		t.Fatalf("problem = %+v", p)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != 500 {
		t.Fatalf("code = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret_admin") {
		t.Fatal("internal error text leaked to the client")
	}
}

func TestRequestIDKeepsValidAndReplacesInvalid(t *testing.T) {
	var seen string
	h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = RequestIDFrom(r.Context()) }))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(RequestIDHeader, "proxy-id-12345")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if seen != "proxy-id-12345" {
		t.Fatalf("valid incoming ID replaced: %q", seen)
	}

	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(RequestIDHeader, "bad id\nwith newline")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if seen == "bad id\nwith newline" || len(seen) != 24 {
		t.Fatalf("invalid incoming ID kept or bad replacement: %q", seen)
	}
}

func TestRecover(t *testing.T) {
	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }), RequestID, Recover(discard))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 500 {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestCORS(t *testing.T) {
	h := CORS([]string{"https://app.example.com"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	r := httptest.NewRequest(http.MethodOptions, "/api/v1/api-keys", nil)
	r.Header.Set("Origin", "https://app.example.com")
	r.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("preflight from allowed origin: code=%d headers=%v", rec.Code, rec.Header())
	}

	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS headers sent to a disallowed origin")
	}
}

func TestReadyz(t *testing.T) {
	fail := false
	h := NewHealth(ReadyCheck{Name: "db", Check: func(context.Context) error {
		if fail {
			return errors.New("down")
		}
		return nil
	}})
	mux := http.NewServeMux()
	h.Register(mux)
	get := func() int {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		return rec.Code
	}
	if c := get(); c != 200 {
		t.Fatalf("ready: %d", c)
	}
	fail = true
	if c := get(); c != 503 {
		t.Fatalf("failing check: %d", c)
	}
	fail = false
	h.SetDraining()
	if c := get(); c != 503 {
		t.Fatalf("draining: %d", c)
	}
}

func TestAccessLogLabelsRouteBehindCloningMiddleware(t *testing.T) {
	reg := prometheus.NewRegistry()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	// Like the API's timeout middleware, this passes a copy of the request
	// inward, so the mux sets Pattern on the copy, not on the outer request.
	type cloneKey struct{}
	clone := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), cloneKey{}, 1)))
		})
	}
	h := Chain(mux, AccessLog(slog.New(slog.DiscardHandler), NewHTTPMetrics(reg), mux), clone)

	for _, path := range []string{"/items/1", "/items/2", "/nope"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}

	got := map[string]uint64{}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "route" {
					got[l.GetValue()] += m.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	if got["GET /items/{id}"] != 2 || got["unmatched"] != 1 || len(got) != 2 {
		t.Fatalf("route samples = %v, want 2 for the pattern and 1 unmatched", got)
	}
}
