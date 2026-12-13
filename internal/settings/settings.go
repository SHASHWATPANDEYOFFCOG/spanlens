// Package settings serves the tenant settings API: retention, sampling,
// quotas and the member list.
package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
	"spanlens/internal/tenancy"
)

// Store is the control-plane access the settings API needs.
type Store interface {
	InTx(ctx context.Context, fn func(q pgstore.Querier) error) error
	GetRetentionPolicy(ctx context.Context, tenantID uuid.UUID) (pgstore.RetentionPolicy, error)
	GetSamplingPolicy(ctx context.Context, tenantID uuid.UUID) (pgstore.SamplingPolicy, error)
	GetQuota(ctx context.Context, tenantID uuid.UUID) (pgstore.Quota, error)
	ListMembers(ctx context.Context, tenantID uuid.UUID) ([]pgstore.ListMembersRow, error)
}

// Propagation tells clients how long a change takes to reach ingest and the
// processor, which cache these settings.
type Propagation struct {
	Quotas   time.Duration // ingest key cache TTL
	Sampling time.Duration // processor policy refresh
}

// Handlers serves /api/v1/settings/* and /api/v1/members.
type Handlers struct {
	store Store
	authn *tenancy.Authenticator
	prop  Propagation
	log   *slog.Logger
}

// New builds the settings handlers.
func New(store Store, authn *tenancy.Authenticator, prop Propagation, log *slog.Logger) *Handlers {
	return &Handlers{store: store, authn: authn, prop: prop, log: log}
}

// Register adds the routes. Everything needs admin; changing quotas needs
// owner, because quotas bound what the tenant can cost the operator.
func (h *Handlers) Register(mux *http.ServeMux) {
	role := func(min auth.Role, fn httpx.HandlerFunc) http.Handler {
		return httpx.Chain(httpx.Handle(h.log, fn), h.authn.Require(min), tenancy.RequireUser)
	}
	mux.Handle("GET /api/v1/settings/retention", role(auth.RoleAdmin, h.getRetention))
	mux.Handle("PUT /api/v1/settings/retention", role(auth.RoleAdmin, h.putRetention))
	mux.Handle("GET /api/v1/settings/sampling", role(auth.RoleAdmin, h.getSampling))
	mux.Handle("PUT /api/v1/settings/sampling", role(auth.RoleAdmin, h.putSampling))
	mux.Handle("GET /api/v1/settings/quotas", role(auth.RoleAdmin, h.getQuotas))
	mux.Handle("PUT /api/v1/settings/quotas", role(auth.RoleOwner, h.putQuotas))
	mux.Handle("GET /api/v1/members", role(auth.RoleAdmin, h.members))
}

func principal(r *http.Request) tenancy.Principal {
	p, _ := tenancy.From(r.Context())
	return p
}

// ---------- retention ----------

// Retention is the retention policy.
type Retention struct {
	TracesDays int       `json:"traces_days"`
	LogsDays   int       `json:"logs_days"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (h *Handlers) getRetention(w http.ResponseWriter, r *http.Request) error {
	row, err := h.store.GetRetentionPolicy(r.Context(), principal(r).TenantID)
	if err != nil {
		return fmt.Errorf("get retention: %w", err)
	}
	httpx.WriteJSON(w, http.StatusOK, Retention{int(row.TracesDays), int(row.LogsDays), row.UpdatedAt})
	return nil
}

type retentionRequest struct {
	TracesDays int `json:"traces_days"`
	LogsDays   int `json:"logs_days"`
}

func (h *Handlers) putRetention(w http.ResponseWriter, r *http.Request) error {
	p := principal(r)
	var req retentionRequest
	if prob := httpx.DecodeJSON(w, r, &req); prob != nil {
		return prob
	}
	var fe []httpx.FieldError
	if req.TracesDays < 1 || req.TracesDays > 365 {
		fe = append(fe, httpx.FieldError{Field: "traces_days", Message: "must be 1 to 365"})
	}
	if req.LogsDays < 1 || req.LogsDays > 365 {
		fe = append(fe, httpx.FieldError{Field: "logs_days", Message: "must be 1 to 365"})
	}
	if len(fe) > 0 {
		return httpx.Validation(fe...)
	}
	var out pgstore.RetentionPolicy
	err := h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		var err error
		out, err = q.UpdateRetentionPolicy(r.Context(), pgstore.UpdateRetentionPolicyParams{
			TracesDays: int16(req.TracesDays), LogsDays: int16(req.LogsDays), TenantID: p.TenantID, //nolint:gosec // bounded above
		})
		if err != nil {
			return fmt.Errorf("update retention: %w", err)
		}
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "settings.retention", nil, map[string]any{"traces_days": req.TracesDays, "logs_days": req.LogsDays})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, Retention{int(out.TracesDays), int(out.LogsDays), out.UpdatedAt})
	return nil
}

// ---------- sampling ----------

// Sampling is the tail sampling policy.
type Sampling struct {
	KeepErrors      bool           `json:"keep_errors"`
	SlowThresholdMs map[string]int `json:"slow_threshold_ms"`
	BaseRate        float64        `json:"base_rate"`
	DecisionWaitMs  int            `json:"decision_wait_ms"`
	UpdatedAt       time.Time      `json:"updated_at"`
	// AppliesWithinS is how long until the processor uses a change.
	AppliesWithinS int `json:"applies_within_s"`
}

func (h *Handlers) sampling(row pgstore.SamplingPolicy) (Sampling, error) {
	slow := map[string]int{}
	if len(row.SlowThresholdMs) > 0 {
		if err := json.Unmarshal(row.SlowThresholdMs, &slow); err != nil {
			return Sampling{}, fmt.Errorf("decode slow thresholds: %w", err)
		}
	}
	return Sampling{
		KeepErrors: row.KeepErrors, SlowThresholdMs: slow, BaseRate: row.BaseRate, DecisionWaitMs: int(row.DecisionWaitMs),
		UpdatedAt: row.UpdatedAt, AppliesWithinS: int(h.prop.Sampling.Seconds()),
	}, nil
}

func (h *Handlers) getSampling(w http.ResponseWriter, r *http.Request) error {
	row, err := h.store.GetSamplingPolicy(r.Context(), principal(r).TenantID)
	if err != nil {
		return fmt.Errorf("get sampling: %w", err)
	}
	out, err := h.sampling(row)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

type samplingRequest struct {
	SlowThresholdMs map[string]int `json:"slow_threshold_ms"`
	BaseRate        float64        `json:"base_rate"`
	DecisionWaitMs  int            `json:"decision_wait_ms"`
}

// Limits on the sampling policy, matching the database checks.
const (
	maxSlowServices = 200
	maxSlowMs       = 600_000
)

func (h *Handlers) putSampling(w http.ResponseWriter, r *http.Request) error {
	p := principal(r)
	var req samplingRequest
	if prob := httpx.DecodeJSON(w, r, &req); prob != nil {
		return prob
	}
	var fe []httpx.FieldError
	if math.IsNaN(req.BaseRate) || req.BaseRate < 0 || req.BaseRate > 1 {
		fe = append(fe, httpx.FieldError{Field: "base_rate", Message: "must be between 0 and 1"})
	}
	if req.DecisionWaitMs < 1000 || req.DecisionWaitMs > 120_000 {
		fe = append(fe, httpx.FieldError{Field: "decision_wait_ms", Message: "must be 1000 to 120000"})
	}
	if req.SlowThresholdMs == nil {
		req.SlowThresholdMs = map[string]int{}
	}
	if len(req.SlowThresholdMs) > maxSlowServices {
		fe = append(fe, httpx.FieldError{Field: "slow_threshold_ms", Message: fmt.Sprintf("may list at most %d services", maxSlowServices)})
	}
	for svc, ms := range req.SlowThresholdMs {
		if n := utf8.RuneCountInString(svc); n < 1 || n > 256 {
			fe = append(fe, httpx.FieldError{Field: "slow_threshold_ms", Message: "service names must be 1 to 256 characters"})
			break
		}
		if ms < 1 || ms > maxSlowMs {
			fe = append(fe, httpx.FieldError{Field: "slow_threshold_ms." + svc, Message: fmt.Sprintf("must be 1 to %d ms", maxSlowMs)})
		}
	}
	if len(fe) > 0 {
		return httpx.Validation(fe...)
	}
	slow, err := json.Marshal(req.SlowThresholdMs)
	if err != nil {
		return err
	}
	var row pgstore.SamplingPolicy
	err = h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		var err error
		row, err = q.UpsertSamplingPolicy(r.Context(), pgstore.UpsertSamplingPolicyParams{
			TenantID: p.TenantID, SlowThresholdMs: slow, BaseRate: req.BaseRate, DecisionWaitMs: int32(req.DecisionWaitMs), //nolint:gosec // bounded above
		})
		if err != nil {
			return fmt.Errorf("update sampling: %w", err)
		}
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "settings.sampling", nil,
			map[string]any{"base_rate": req.BaseRate, "decision_wait_ms": req.DecisionWaitMs, "slow_services": len(req.SlowThresholdMs)})
	})
	if err != nil {
		return err
	}
	out, err := h.sampling(row)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// ---------- quotas ----------

// Quotas are the tenant's ingest limits.
type Quotas struct {
	SpansPerSec     int       `json:"spans_per_sec"`
	LogsPerSec      int       `json:"logs_per_sec"`
	MaxPayloadBytes int       `json:"max_payload_bytes"`
	UpdatedAt       time.Time `json:"updated_at"`
	// Editable is whether the caller may change them (owners only).
	Editable       bool `json:"editable"`
	AppliesWithinS int  `json:"applies_within_s"`
}

func (h *Handlers) quotas(q pgstore.Quota, role auth.Role) Quotas {
	return Quotas{
		SpansPerSec: int(q.SpansPerSec), LogsPerSec: int(q.LogsPerSec), MaxPayloadBytes: int(q.MaxPayloadBytes),
		UpdatedAt: q.UpdatedAt, Editable: role.AtLeast(auth.RoleOwner), AppliesWithinS: int(h.prop.Quotas.Seconds()),
	}
}

func (h *Handlers) getQuotas(w http.ResponseWriter, r *http.Request) error {
	p := principal(r)
	row, err := h.store.GetQuota(r.Context(), p.TenantID)
	if err != nil {
		return fmt.Errorf("get quotas: %w", err)
	}
	httpx.WriteJSON(w, http.StatusOK, h.quotas(row, p.Role))
	return nil
}

type quotaRequest struct {
	SpansPerSec     int `json:"spans_per_sec"`
	LogsPerSec      int `json:"logs_per_sec"`
	MaxPayloadBytes int `json:"max_payload_bytes"`
}

// Quota bounds. The rate ceiling keeps one tenant from claiming more than
// a single-node deployment can take; the payload bounds match the database.
const (
	maxRate    = 1_000_000
	minPayload = 1024
	maxPayload = 64 << 20
)

func (h *Handlers) putQuotas(w http.ResponseWriter, r *http.Request) error {
	p := principal(r)
	var req quotaRequest
	if prob := httpx.DecodeJSON(w, r, &req); prob != nil {
		return prob
	}
	var fe []httpx.FieldError
	if req.SpansPerSec < 1 || req.SpansPerSec > maxRate {
		fe = append(fe, httpx.FieldError{Field: "spans_per_sec", Message: fmt.Sprintf("must be 1 to %d", maxRate)})
	}
	if req.LogsPerSec < 1 || req.LogsPerSec > maxRate {
		fe = append(fe, httpx.FieldError{Field: "logs_per_sec", Message: fmt.Sprintf("must be 1 to %d", maxRate)})
	}
	if req.MaxPayloadBytes < minPayload || req.MaxPayloadBytes > maxPayload {
		fe = append(fe, httpx.FieldError{Field: "max_payload_bytes", Message: fmt.Sprintf("must be %d to %d", minPayload, maxPayload)})
	}
	if len(fe) > 0 {
		return httpx.Validation(fe...)
	}
	var row pgstore.Quota
	err := h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		var err error
		row, err = q.UpdateQuota(r.Context(), pgstore.UpdateQuotaParams{
			SpansPerSec: int32(req.SpansPerSec), LogsPerSec: int32(req.LogsPerSec), MaxPayloadBytes: int32(req.MaxPayloadBytes), //nolint:gosec // bounded above
			TenantID: p.TenantID,
		})
		if err != nil {
			return fmt.Errorf("update quotas: %w", err)
		}
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "settings.quotas", nil,
			map[string]any{"spans_per_sec": req.SpansPerSec, "logs_per_sec": req.LogsPerSec, "max_payload_bytes": req.MaxPayloadBytes})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, h.quotas(row, p.Role))
	return nil
}

// ---------- members ----------

// Member is one user in the workspace.
type Member struct {
	UserID   string    `json:"user_id"`
	Email    string    `json:"email"`
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

func (h *Handlers) members(w http.ResponseWriter, r *http.Request) error {
	rows, err := h.store.ListMembers(r.Context(), principal(r).TenantID)
	if err != nil {
		return fmt.Errorf("list members: %w", err)
	}
	out := make([]Member, 0, len(rows))
	for _, m := range rows {
		out = append(out, Member{UserID: m.ID.String(), Email: m.Email, Role: m.Role, JoinedAt: m.CreatedAt})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"members": out})
	return nil
}
