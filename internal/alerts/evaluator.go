package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"

	"spanlens/internal/chstore"
	"spanlens/internal/pgstore"
	"spanlens/internal/query"
)

// LockKey names the advisory lock that elects the evaluator leader.
const LockKey = "spanlens-alerts"

// Store is the control-plane access the evaluator needs.
type Store interface {
	InTx(ctx context.Context, fn func(q pgstore.Querier) error) error
	ListEnabledAlertRules(ctx context.Context) ([]pgstore.ListEnabledAlertRulesRow, error)
	RecordAlertEvaluation(ctx context.Context, arg pgstore.RecordAlertEvaluationParams) error
	ListDueDeliveries(ctx context.Context, rowLimit int32) ([]pgstore.ListDueDeliveriesRow, error)
	MarkDeliveryDelivered(ctx context.Context, arg pgstore.MarkDeliveryDeliveredParams) error
	MarkDeliveryRetry(ctx context.Context, arg pgstore.MarkDeliveryRetryParams) error
	MarkDeliveryFailed(ctx context.Context, arg pgstore.MarkDeliveryFailedParams) error
}

// Source measures rules against telemetry (ClickHouse).
type Source interface {
	AlertValue(ctx context.Context, q chstore.AlertQuery) (float64, bool, error)
	AlertExamples(ctx context.Context, q chstore.AlertQuery, minMs float64) ([]string, error)
}

// Lease is a held leader lock.
type Lease interface {
	Alive(ctx context.Context) error
	Release(ctx context.Context)
}

// LeaderFunc tries to become leader. It returns (nil, nil) when another
// instance leads.
type LeaderFunc func(ctx context.Context) (Lease, error)

// Config tunes the evaluator.
type Config struct {
	Interval     time.Duration // between evaluation rounds; 30 s by default
	AppURL       string        // for trace links in notifications; optional
	AllowPrivate bool          // local development only
	Concurrency  int           // rules measured at once; 4 by default
}

// Evaluator measures every enabled rule each round, records state changes
// and sends their notifications. Only the instance holding the leader lock
// does any of it.
type Evaluator struct {
	store  Store
	src    Source
	lead   LeaderFunc
	box    *Box
	client *http.Client
	cfg    Config
	log    *slog.Logger
	now    func() time.Time

	evaluations   *prometheus.CounterVec
	transitions   *prometheus.CounterVec
	notifications *prometheus.CounterVec
	leader        prometheus.Gauge
}

// NewEvaluator builds an evaluator; reg may be nil in tests.
func NewEvaluator(store Store, src Source, lead LeaderFunc, box *Box, cfg Config, log *slog.Logger, reg prometheus.Registerer) *Evaluator {
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	e := &Evaluator{
		store: store, src: src, lead: lead, box: box, cfg: cfg, log: log, now: time.Now,
		client: NewHTTPClient(10*time.Second, cfg.AllowPrivate),
		evaluations: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_alert_evaluations_total", Help: "Alert rule evaluations by result (ok, error).",
		}, []string{"result"}),
		transitions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_alert_transitions_total", Help: "Alert state changes by new state.",
		}, []string{"to"}),
		notifications: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_alert_notifications_total", Help: "Webhook delivery attempts by result (delivered, retry, failed).",
		}, []string{"result"}),
		leader: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "spanlens_alert_evaluator_leader", Help: "1 while this instance holds the evaluator lock.",
		}),
	}
	if reg != nil {
		reg.MustRegister(e.evaluations, e.transitions, e.notifications, e.leader)
	}
	return e
}

// Run evaluates every Interval until ctx ends. Followers retry the lock on
// every tick, so a new leader takes over within one interval of the old
// one's connection closing.
func (e *Evaluator) Run(ctx context.Context) {
	t := time.NewTicker(e.cfg.Interval)
	defer t.Stop()
	var lease Lease
	defer func() {
		if lease != nil {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			lease.Release(rctx)
			cancel()
			e.leader.Set(0)
		}
	}()
	for {
		lease = e.round(ctx, lease)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// round runs one tick and returns the lease to keep.
func (e *Evaluator) round(ctx context.Context, lease Lease) Lease {
	if lease != nil {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := lease.Alive(pctx)
		cancel()
		if err != nil {
			e.log.Warn("lost alert evaluator lock connection; stepping down", slog.Any("err", err))
			lease.Release(context.WithoutCancel(ctx))
			lease = nil
			e.leader.Set(0)
		}
	}
	if lease == nil {
		l, err := e.lead(ctx)
		if err != nil {
			e.log.Warn("alert evaluator lock", slog.Any("err", err))
			return nil
		}
		if l == nil {
			return nil // another instance leads
		}
		e.log.Info("alert evaluator is leader")
		e.leader.Set(1)
		lease = l
	}
	rctx, cancel := context.WithTimeout(ctx, e.cfg.Interval)
	defer cancel()
	if err := e.Tick(rctx); err != nil && ctx.Err() == nil {
		e.log.Warn("alert evaluation round", slog.Any("err", err))
	}
	return lease
}

// Tick evaluates all enabled rules once, then sends due notifications.
func (e *Evaluator) Tick(ctx context.Context) error {
	rules, err := e.store.ListEnabledAlertRules(ctx)
	if err != nil {
		return fmt.Errorf("list rules: %w", err)
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(e.cfg.Concurrency)
	for _, r := range rules {
		g.Go(func() error {
			if err := e.evaluate(gctx, r); err != nil {
				e.evaluations.WithLabelValues("error").Inc()
				// The error names the rule, never the webhook URL or secret.
				e.log.Warn("evaluate alert rule", slog.String("rule_id", r.ID.String()), slog.Any("err", err))
				return nil
			}
			e.evaluations.WithLabelValues("ok").Inc()
			return nil
		})
	}
	_ = g.Wait()
	return e.deliver(ctx)
}

func specOf(r pgstore.ListEnabledAlertRulesRow) Spec {
	return Spec{
		Name: r.Name, Kind: Kind(r.Kind), Service: r.Service, SpanName: r.SpanName, LogQuery: r.LogQuery,
		Comparator: Comparator(r.Comparator), Threshold: r.Threshold, WindowS: int(r.WindowS), ForS: int(r.ForS),
		Severity: Severity(r.Severity),
	}
}

// Measurement is a rule's value at one moment.
type Measurement struct {
	Value    *float64 // nil when the window had no data
	Breached bool
	Query    chstore.AlertQuery
}

// Measure computes s's value over the window ending at now.
func Measure(ctx context.Context, src Source, tenant string, s Spec, now time.Time) (Measurement, error) {
	q := chstore.AlertQuery{
		TenantID: tenant, Kind: string(s.Kind), Service: s.Service, SpanName: s.SpanName,
		LogTokens: query.Tokens(s.LogQuery), Start: now.Add(-s.Window()), End: now,
	}
	v, ok, err := src.AlertValue(ctx, q)
	if err != nil {
		return Measurement{}, err
	}
	m := Measurement{Query: q}
	if ok {
		m.Value = &v
		m.Breached = s.Comparator.Breached(v, s.Threshold)
	}
	return m, nil
}

// Examples finds up to 3 traces that illustrate s's condition.
func Examples(ctx context.Context, src Source, s Spec, m Measurement) []string {
	minMs := 0.0
	if s.Kind == KindP95Latency && (s.Comparator == GT || s.Comparator == GTE) {
		minMs = s.Threshold
	}
	ids, err := src.AlertExamples(ctx, m.Query, minMs)
	if err != nil {
		return []string{}
	}
	return ids
}

func (e *Evaluator) evaluate(ctx context.Context, r pgstore.ListEnabledAlertRulesRow) error {
	s := specOf(r)
	now := e.now()
	m, err := Measure(ctx, e.src, r.TenantID.String(), s, now)
	if err != nil {
		return err
	}
	cur := Status{State: State(r.State), Since: r.Since, ClearSince: r.ClearSince}
	next, changed := Step(cur, m.Breached, now, Timing{For: s.For(), Window: s.Window()})
	record := pgstore.RecordAlertEvaluationParams{
		State: string(next.State), Since: next.Since, ClearSince: next.ClearSince,
		LastValue: m.Value, EvaluatedAt: &now, RuleID: r.ID,
	}
	if !changed {
		return e.store.RecordAlertEvaluation(ctx, record)
	}

	examples := []string{}
	if next.State != StateOK {
		examples = Examples(ctx, e.src, s, m)
	}
	body, err := json.Marshal(Notification{
		Type: TypeStateChanged, Timestamp: now,
		Data: BuildData(e.cfg.AppURL, r.ID, s, cur.State, next.State, m.Value, examples),
	})
	if err != nil {
		return err
	}
	deliveryID, err := uuid.NewV7()
	if err != nil {
		return err
	}
	err = e.store.InTx(ctx, func(q pgstore.Querier) error {
		if err := q.RecordAlertEvaluation(ctx, record); err != nil {
			return err
		}
		eventID, err := q.InsertAlertEvent(ctx, pgstore.InsertAlertEventParams{
			RuleID: r.ID, TenantID: r.TenantID, FromState: string(cur.State), ToState: string(next.State),
			Value: m.Value, ExampleTraceIds: examples, At: now,
		})
		if err != nil {
			return err
		}
		return q.InsertNotificationDelivery(ctx, pgstore.InsertNotificationDeliveryParams{
			ID: deliveryID, EventID: eventID, RuleID: r.ID, Payload: body,
		})
	})
	if err != nil {
		return fmt.Errorf("record transition: %w", err)
	}
	e.transitions.WithLabelValues(string(next.State)).Inc()
	e.log.Info("alert state changed", slog.String("rule_id", r.ID.String()),
		slog.String("from", string(cur.State)), slog.String("to", string(next.State)))
	return nil
}

// BuildData fills a notification body for rule id.
func BuildData(appURL string, id uuid.UUID, s Spec, from, to State, v *float64, examples []string) NotificationData {
	d := NotificationData{
		RuleID: id.String(), RuleName: s.Name, Kind: s.Kind, Service: s.Service, SpanName: s.SpanName,
		LogQuery: s.LogQuery, Comparator: s.Comparator, Threshold: s.Threshold, Unit: s.Kind.Unit(),
		WindowS: s.WindowS, Severity: s.Severity, FromState: from, ToState: to, Value: v,
		ExampleTraceIDs: examples,
	}
	if appURL != "" {
		for _, t := range examples {
			d.TraceURLs = append(d.TraceURLs, appURL+"/traces/"+t)
		}
	}
	return d
}

// deliveryBatch bounds sends per round so one round fits its interval.
const deliveryBatch = 50

func (e *Evaluator) deliver(ctx context.Context) error {
	due, err := e.store.ListDueDeliveries(ctx, deliveryBatch)
	if err != nil {
		return fmt.Errorf("list due deliveries: %w", err)
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res := e.attempt(ctx, d)
		now := e.now()
		code := codePtr(res.StatusCode)
		switch next, retry := NextAttempt(int(d.Attempts)+1, now); {
		case res.OK():
			err = e.store.MarkDeliveryDelivered(ctx, pgstore.MarkDeliveryDeliveredParams{StatusCode: code, ID: d.ID})
			e.notifications.WithLabelValues("delivered").Inc()
		case retry:
			msg := res.Summary()
			err = e.store.MarkDeliveryRetry(ctx, pgstore.MarkDeliveryRetryParams{StatusCode: code, LastError: &msg, NextAttemptAt: next, ID: d.ID})
			e.notifications.WithLabelValues("retry").Inc()
		default:
			msg := res.Summary()
			err = e.store.MarkDeliveryFailed(ctx, pgstore.MarkDeliveryFailedParams{StatusCode: code, LastError: &msg, ID: d.ID})
			e.notifications.WithLabelValues("failed").Inc()
		}
		if err != nil {
			return fmt.Errorf("record delivery: %w", err)
		}
	}
	return nil
}

var errNoSecret = errors.New("webhook secret could not be decrypted; rotate the rule's secret")

func (e *Evaluator) attempt(ctx context.Context, d pgstore.ListDueDeliveriesRow) DeliveryResult {
	secret, err := e.box.Open(d.SecretCiphertext, d.TenantID[:])
	if err != nil {
		return DeliveryResult{Err: errNoSecret}
	}
	if err := CheckWebhookURL(d.WebhookUrl, e.cfg.AllowPrivate); err != nil {
		return DeliveryResult{Err: fmt.Errorf("webhook URL %w", err)}
	}
	return Send(ctx, e.client, d.WebhookUrl, string(secret), d.ID.String(), e.now(), d.Payload)
}

func codePtr(c int) *int32 {
	if c == 0 {
		return nil
	}
	v := int32(c) //nolint:gosec // HTTP status codes fit in int32
	return &v
}
