package alerts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/chstore"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
	"spanlens/internal/tenancy"
)

// HandlerStore is the control-plane access the alert API needs.
type HandlerStore interface {
	InTx(ctx context.Context, fn func(q pgstore.Querier) error) error
	ListAlertRules(ctx context.Context, tenantID uuid.UUID) ([]pgstore.ListAlertRulesRow, error)
	GetAlertRule(ctx context.Context, arg pgstore.GetAlertRuleParams) (pgstore.GetAlertRuleRow, error)
	GetAlertRuleSecret(ctx context.Context, arg pgstore.GetAlertRuleSecretParams) (pgstore.GetAlertRuleSecretRow, error)
	ListAlertEvents(ctx context.Context, arg pgstore.ListAlertEventsParams) ([]pgstore.ListAlertEventsRow, error)
	ListEventDeliveries(ctx context.Context, eventIDs []uuid.UUID) ([]pgstore.ListEventDeliveriesRow, error)
}

// Handlers serves /api/v1/alert-rules and /api/v1/alert-events.
type Handlers struct {
	store  HandlerStore
	src    Source
	box    *Box
	authn  *tenancy.Authenticator
	cfg    Config
	client *http.Client
	log    *slog.Logger
	now    func() time.Time
}

// NewHandlers builds the alert API.
func NewHandlers(store HandlerStore, src Source, box *Box, authn *tenancy.Authenticator, cfg Config, log *slog.Logger) *Handlers {
	return &Handlers{
		store: store, src: src, box: box, authn: authn, cfg: cfg, log: log, now: time.Now,
		client: NewHTTPClient(10*time.Second, cfg.AllowPrivate),
	}
}

// Register adds the routes. Rules need the developer role; the event
// history is readable by viewers and query keys.
func (h *Handlers) Register(mux *http.ServeMux) {
	dev := func(fn httpx.HandlerFunc) http.Handler {
		return httpx.Chain(httpx.Handle(h.log, fn), h.authn.Require(auth.RoleDeveloper), tenancy.RequireUser)
	}
	mux.Handle("GET /api/v1/alert-rules", dev(h.list))
	mux.Handle("POST /api/v1/alert-rules", dev(h.create))
	mux.Handle("GET /api/v1/alert-rules/{id}", dev(h.get))
	mux.Handle("PATCH /api/v1/alert-rules/{id}", dev(h.update))
	mux.Handle("DELETE /api/v1/alert-rules/{id}", dev(h.remove))
	mux.Handle("POST /api/v1/alert-rules/{id}/test", dev(h.test))
	mux.Handle("GET /api/v1/alert-events", httpx.Chain(httpx.Handle(h.log, h.events), h.authn.Require(auth.RoleViewer)))
}

// RuleBody is a rule as the API returns it. The webhook URL is masked to
// its origin because such URLs often embed a token; the signing secret is
// never returned after creation or rotation.
type RuleBody struct {
	ID string `json:"id"`
	Spec
	WebhookURL string    `json:"webhook_url"`
	CreatedBy  *string   `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	State      StateBody `json:"state"`
}

// StateBody is a rule's current state.
type StateBody struct {
	State           State      `json:"state"`
	Since           time.Time  `json:"since"`
	LastValue       *float64   `json:"last_value"`
	LastEvaluatedAt *time.Time `json:"last_evaluated_at"`
}

// MaskURL keeps the scheme and host and hides the rest.
func MaskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "…"
	}
	out := u.Scheme + "://" + u.Host
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		out += "/…"
	}
	return out
}

func ruleBody(r pgstore.GetAlertRuleRow) RuleBody {
	b := RuleBody{
		ID: r.ID.String(),
		Spec: Spec{
			Name: r.Name, Kind: Kind(r.Kind), Service: r.Service, SpanName: r.SpanName, LogQuery: r.LogQuery,
			Comparator: Comparator(r.Comparator), Threshold: r.Threshold, WindowS: int(r.WindowS), ForS: int(r.ForS),
			Severity: Severity(r.Severity), Enabled: r.Enabled,
		},
		WebhookURL: MaskURL(r.WebhookUrl), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		State: StateBody{State: State(r.State), Since: r.Since, LastValue: r.LastValue, LastEvaluatedAt: r.LastEvaluatedAt},
	}
	if r.CreatedBy != nil {
		s := r.CreatedBy.String()
		b.CreatedBy = &s
	}
	return b
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	rows, err := h.store.ListAlertRules(r.Context(), p.TenantID)
	if err != nil {
		return fmt.Errorf("list alert rules: %w", err)
	}
	out := make([]RuleBody, 0, len(rows))
	for _, row := range rows {
		out = append(out, ruleBody(pgstore.GetAlertRuleRow(row)))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"alert_rules": out})
	return nil
}

func (h *Handlers) load(ctx context.Context, tenant uuid.UUID, raw string) (pgstore.GetAlertRuleRow, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return pgstore.GetAlertRuleRow{}, httpx.NotFound("no such alert rule")
	}
	row, err := h.store.GetAlertRule(ctx, pgstore.GetAlertRuleParams{ID: id, TenantID: tenant})
	if pgstore.IsNotFound(err) {
		return row, httpx.NotFound("no such alert rule")
	}
	if err != nil {
		return row, fmt.Errorf("get alert rule: %w", err)
	}
	return row, nil
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	row, err := h.load(r.Context(), p.TenantID, r.PathValue("id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"alert_rule": ruleBody(row)})
	return nil
}

// validate checks s and its webhook URL, returning a 422 problem.
func (h *Handlers) validate(s Spec) error {
	errs := s.Validate()
	if len(errs) == 0 || !hasField(errs, "webhook_url") {
		if err := CheckWebhookURL(s.WebhookURL, h.cfg.AllowPrivate); err != nil {
			errs = append(errs, FieldError{"webhook_url", err.Error()})
		}
	}
	if len(errs) == 0 {
		return nil
	}
	fe := make([]httpx.FieldError, len(errs))
	for i, e := range errs {
		fe[i] = httpx.FieldError{Field: e.Field, Message: e.Message}
	}
	return httpx.Validation(fe...)
}

func hasField(errs []FieldError, f string) bool {
	for _, e := range errs {
		if e.Field == f {
			return true
		}
	}
	return false
}

type secretResponse struct {
	AlertRule RuleBody `json:"alert_rule"`
	// Secret signs this rule's webhooks. It is returned once, here.
	Secret string `json:"secret"`
}

func (h *Handlers) newSecret(tenant uuid.UUID) (string, []byte, error) {
	secret, err := GenerateSecret()
	if err != nil {
		return "", nil, err
	}
	sealed, err := h.box.Seal([]byte(secret), tenant[:])
	if err != nil {
		return "", nil, fmt.Errorf("encrypt webhook secret: %w", err)
	}
	return secret, sealed, nil
}

func (h *Handlers) create(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	var s Spec
	if prob := httpx.DecodeJSON(w, r, &s); prob != nil {
		return prob
	}
	s.Normalize()
	if err := h.validate(s); err != nil {
		return err
	}
	secret, sealed, err := h.newSecret(p.TenantID)
	if err != nil {
		return err
	}
	var id uuid.UUID
	err = h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		row, err := q.CreateAlertRule(r.Context(), pgstore.CreateAlertRuleParams{
			TenantID: p.TenantID, Name: s.Name, Kind: string(s.Kind), Service: s.Service, SpanName: s.SpanName,
			LogQuery: s.LogQuery, Comparator: string(s.Comparator), Threshold: s.Threshold,
			WindowS: int32(s.WindowS), ForS: int32(s.ForS), //nolint:gosec // bounded by Validate
			Severity: string(s.Severity), WebhookUrl: s.WebhookURL, SecretCiphertext: sealed, Enabled: s.Enabled, CreatedBy: &p.UserID,
		})
		if err != nil {
			return fmt.Errorf("create alert rule: %w", err)
		}
		id = row.ID
		if err := q.CreateAlertState(r.Context(), row.ID); err != nil {
			return fmt.Errorf("create alert state: %w", err)
		}
		target := row.ID.String()
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "alert_rule.create", &target, map[string]any{"kind": row.Kind, "service": row.Service})
	})
	if err != nil {
		return err
	}
	row, err := h.load(r.Context(), p.TenantID, id.String())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, secretResponse{AlertRule: ruleBody(row), Secret: secret})
	return nil
}

// patchRequest changes only the fields present. Omitting webhook_url keeps
// the stored URL, since the API only ever shows it masked.
type patchRequest struct {
	Name         *string     `json:"name"`
	Kind         *Kind       `json:"kind"`
	Service      *string     `json:"service"`
	SpanName     *string     `json:"span_name"`
	LogQuery     *string     `json:"log_query"`
	Comparator   *Comparator `json:"comparator"`
	Threshold    *float64    `json:"threshold"`
	WindowS      *int        `json:"window_s"`
	ForS         *int        `json:"for_s"`
	Severity     *Severity   `json:"severity"`
	WebhookURL   *string     `json:"webhook_url"`
	Enabled      *bool       `json:"enabled"`
	RotateSecret bool        `json:"rotate_secret"`
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

func (h *Handlers) update(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	var req patchRequest
	if prob := httpx.DecodeJSON(w, r, &req); prob != nil {
		return prob
	}
	cur, err := h.load(r.Context(), p.TenantID, r.PathValue("id"))
	if err != nil {
		return err
	}
	stored, err := h.store.GetAlertRuleSecret(r.Context(), pgstore.GetAlertRuleSecretParams{ID: cur.ID, TenantID: p.TenantID})
	if err != nil {
		return fmt.Errorf("get alert rule: %w", err)
	}
	s := ruleBody(cur).Spec
	s.WebhookURL = stored.WebhookUrl
	set(&s.Name, req.Name)
	set(&s.Kind, req.Kind)
	set(&s.Service, req.Service)
	set(&s.SpanName, req.SpanName)
	set(&s.LogQuery, req.LogQuery)
	set(&s.Comparator, req.Comparator)
	set(&s.Threshold, req.Threshold)
	set(&s.WindowS, req.WindowS)
	set(&s.ForS, req.ForS)
	set(&s.Severity, req.Severity)
	set(&s.WebhookURL, req.WebhookURL)
	set(&s.Enabled, req.Enabled)
	s.Normalize()
	if err := h.validate(s); err != nil {
		return err
	}
	// A change to what is measured makes the old state meaningless; a
	// change of name, severity, URL or enabled does not.
	conditionChanged := s.Kind != Kind(cur.Kind) || s.Service != cur.Service || s.SpanName != cur.SpanName ||
		s.LogQuery != cur.LogQuery || s.Comparator != Comparator(cur.Comparator) || s.Threshold != cur.Threshold ||
		s.WindowS != int(cur.WindowS) || s.ForS != int(cur.ForS) || (!s.Enabled && cur.Enabled)

	var secret string
	err = h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		if _, err := q.UpdateAlertRule(r.Context(), pgstore.UpdateAlertRuleParams{
			Name: s.Name, Kind: string(s.Kind), Service: s.Service, SpanName: s.SpanName, LogQuery: s.LogQuery,
			Comparator: string(s.Comparator), Threshold: s.Threshold,
			WindowS: int32(s.WindowS), ForS: int32(s.ForS), //nolint:gosec // bounded by Validate
			Severity: string(s.Severity), WebhookUrl: s.WebhookURL, Enabled: s.Enabled, ID: cur.ID, TenantID: p.TenantID,
		}); err != nil {
			return fmt.Errorf("update alert rule: %w", err)
		}
		if conditionChanged {
			if err := q.ResetAlertState(r.Context(), cur.ID); err != nil {
				return fmt.Errorf("reset alert state: %w", err)
			}
		}
		meta := map[string]any{"condition_changed": conditionChanged}
		if req.RotateSecret {
			plain, sealed, err := h.newSecret(p.TenantID)
			if err != nil {
				return err
			}
			if _, err := q.RotateAlertRuleSecret(r.Context(), pgstore.RotateAlertRuleSecretParams{SecretCiphertext: sealed, ID: cur.ID, TenantID: p.TenantID}); err != nil {
				return fmt.Errorf("rotate secret: %w", err)
			}
			secret = plain
			meta["secret_rotated"] = true
		}
		target := cur.ID.String()
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "alert_rule.update", &target, meta)
	})
	if err != nil {
		return err
	}
	row, err := h.load(r.Context(), p.TenantID, cur.ID.String())
	if err != nil {
		return err
	}
	if secret != "" {
		httpx.WriteJSON(w, http.StatusOK, secretResponse{AlertRule: ruleBody(row), Secret: secret})
		return nil
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"alert_rule": ruleBody(row)})
	return nil
}

func (h *Handlers) remove(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NotFound("no such alert rule")
	}
	err = h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		row, err := q.DeleteAlertRule(r.Context(), pgstore.DeleteAlertRuleParams{ID: id, TenantID: p.TenantID})
		if pgstore.IsNotFound(err) {
			return httpx.NotFound("no such alert rule")
		}
		if err != nil {
			return fmt.Errorf("delete alert rule: %w", err)
		}
		target := row.ID.String()
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "alert_rule.delete", &target, map[string]any{"name": row.Name})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// TestResult is what POST /alert-rules/{id}/test returns.
type TestResult struct {
	Value        *float64      `json:"value"`
	Breached     bool          `json:"breached"`
	Notification Notification  `json:"notification"`
	Delivery     *TestDelivery `json:"delivery,omitempty"`
}

// TestDelivery reports a sent test notification.
type TestDelivery struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code,omitempty"`
	Error      string `json:"error,omitempty"`
}

// test measures the rule now and shows the notification it would send.
// With ?send=true it also sends a test notification (type alert.test) to
// the webhook, synchronously, and reports the response status. The rule's
// state is not changed.
func (h *Handlers) test(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	send := r.URL.Query().Get("send") == "true"
	row, err := h.load(r.Context(), p.TenantID, r.PathValue("id"))
	if err != nil {
		return err
	}
	s := ruleBody(row).Spec
	now := h.now()
	m, err := Measure(r.Context(), h.src, p.TenantID.String(), s, now)
	if err != nil {
		return storageProblem(err)
	}
	to := StateOK
	if m.Breached {
		to = StateFiring
	}
	examples := []string{}
	if m.Breached {
		examples = Examples(r.Context(), h.src, s, m)
	}
	n := Notification{Type: TypeTest, Timestamp: now, Data: BuildData(h.cfg.AppURL, row.ID, s, State(row.State), to, m.Value, examples)}
	res := TestResult{Value: m.Value, Breached: m.Breached, Notification: n}
	if send {
		stored, err := h.store.GetAlertRuleSecret(r.Context(), pgstore.GetAlertRuleSecretParams{ID: row.ID, TenantID: p.TenantID})
		if err != nil {
			return fmt.Errorf("get alert rule: %w", err)
		}
		plain, err := h.box.Open(stored.SecretCiphertext, p.TenantID[:])
		if err != nil {
			return httpx.Conflict("the stored webhook secret cannot be decrypted; rotate it")
		}
		body, err := json.Marshal(n)
		if err != nil {
			return err
		}
		msgID, err := uuid.NewV7()
		if err != nil {
			return err
		}
		out := Send(r.Context(), h.client, stored.WebhookUrl, string(plain), msgID.String(), now, body)
		res.Delivery = &TestDelivery{OK: out.OK(), StatusCode: out.StatusCode}
		if !out.OK() {
			res.Delivery.Error = out.Summary()
		}
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

func storageProblem(err error) error {
	switch {
	case errors.Is(err, chstore.ErrQueryLimit):
		return httpx.QueryLimit("measuring this rule hit a query limit; use a shorter window")
	case errors.Is(err, chstore.ErrUnavailable):
		return httpx.Unavailable("telemetry storage is unavailable")
	}
	return err
}

// EventBody is one state change with its deliveries.
type EventBody struct {
	ID              string         `json:"id"`
	RuleID          string         `json:"rule_id"`
	RuleName        string         `json:"rule_name"`
	FromState       State          `json:"from_state"`
	ToState         State          `json:"to_state"`
	Value           *float64       `json:"value"`
	ExampleTraceIDs []string       `json:"example_trace_ids"`
	At              time.Time      `json:"at"`
	Deliveries      []DeliveryBody `json:"deliveries"`
}

// DeliveryBody is one notification's delivery status.
type DeliveryBody struct {
	ID             string     `json:"id"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempts"`
	LastStatusCode *int32     `json:"last_status_code"`
	LastError      *string    `json:"last_error"`
	DeliveredAt    *time.Time `json:"delivered_at"`
}

type eventCursor struct {
	At int64  `json:"t"`
	ID string `json:"id"`
}

func decodeEventCursor(raw string) (time.Time, uuid.UUID, bool) {
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, uuid.UUID{}, false
	}
	var c eventCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return time.Time{}, uuid.UUID{}, false
	}
	id, err := uuid.Parse(c.ID)
	if err != nil {
		return time.Time{}, uuid.UUID{}, false
	}
	return time.Unix(0, c.At).UTC(), id, true
}

func (h *Handlers) events(w http.ResponseWriter, r *http.Request) error {
	p, _ := tenancy.From(r.Context())
	q := r.URL.Query()
	arg := pgstore.ListAlertEventsParams{TenantID: p.TenantID, RowLimit: 50}
	var fe []httpx.FieldError
	if raw := q.Get("rule_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			fe = append(fe, httpx.FieldError{Field: "rule_id", Message: "must be a UUID"})
		} else {
			arg.RuleID = &id
		}
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			fe = append(fe, httpx.FieldError{Field: "limit", Message: "must be 1 to 200"})
		} else {
			arg.RowLimit = int32(n) //nolint:gosec // bounded above
		}
	}
	if raw := q.Get("cursor"); raw != "" {
		if at, id, ok := decodeEventCursor(raw); ok {
			arg.BeforeAt, arg.BeforeID = &at, &id
		} else {
			fe = append(fe, httpx.FieldError{Field: "cursor", Message: "is not a cursor returned by this API"})
		}
	}
	if len(fe) > 0 {
		return httpx.BadParams(fe...)
	}
	limit := arg.RowLimit
	arg.RowLimit++
	rows, err := h.store.ListAlertEvents(r.Context(), arg)
	if err != nil {
		return fmt.Errorf("list alert events: %w", err)
	}
	more := len(rows) > int(limit)
	if more {
		rows = rows[:limit]
	}
	ids := make([]uuid.UUID, len(rows))
	for i, e := range rows {
		ids[i] = e.ID
	}
	byEvent := map[uuid.UUID][]DeliveryBody{}
	if len(ids) > 0 {
		ds, err := h.store.ListEventDeliveries(r.Context(), ids)
		if err != nil {
			return fmt.Errorf("list deliveries: %w", err)
		}
		for _, d := range ds {
			byEvent[d.EventID] = append(byEvent[d.EventID], DeliveryBody{
				ID: d.ID.String(), Status: d.Status, Attempts: int(d.Attempts),
				LastStatusCode: d.LastStatusCode, LastError: d.LastError, DeliveredAt: d.DeliveredAt,
			})
		}
	}
	out := make([]EventBody, 0, len(rows))
	for _, e := range rows {
		ds := byEvent[e.ID]
		if ds == nil {
			ds = []DeliveryBody{}
		}
		out = append(out, EventBody{
			ID: e.ID.String(), RuleID: e.RuleID.String(), RuleName: e.RuleName, FromState: State(e.FromState),
			ToState: State(e.ToState), Value: e.Value, ExampleTraceIDs: e.ExampleTraceIds, At: e.At, Deliveries: ds,
		})
	}
	body := map[string]any{"alert_events": out}
	if more && len(rows) > 0 {
		last := rows[len(rows)-1]
		c, _ := json.Marshal(eventCursor{At: last.At.UnixNano(), ID: last.ID.String()})
		body["next_cursor"] = base64.RawURLEncoding.EncodeToString(c)
	}
	httpx.WriteJSON(w, http.StatusOK, body)
	return nil
}
