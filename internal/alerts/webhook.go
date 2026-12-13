package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Standard Webhooks (standardwebhooks.com) signing: the signed content is
// "<webhook-id>.<webhook-timestamp>.<body>", signed with HMAC-SHA256 under
// the secret's key bytes. Three headers carry it:
//
//	webhook-id:        unique per message, constant across retries
//	webhook-timestamp: Unix seconds; receivers reject old ones (replay)
//	webhook-signature: "v1,<base64 signature>"; space-separated if several
//
// Receivers recompute the HMAC and compare in constant time.

// Sign returns the webhook-signature header value.
func Sign(secret, msgID string, ts time.Time, body []byte) (string, error) {
	key, err := secretKey(secret)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msgID + "." + strconv.FormatInt(ts.Unix(), 10) + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// Verify checks a webhook-signature header the way a receiver would,
// including the timestamp tolerance. It is used by tests and documents the
// receiver side.
func Verify(secret, msgID, tsHeader, sigHeader string, body []byte, now time.Time, tolerance time.Duration) bool {
	sec, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return false
	}
	ts := time.Unix(sec, 0)
	if now.Sub(ts) > tolerance || ts.Sub(now) > tolerance {
		return false
	}
	want, err := Sign(secret, msgID, ts, body)
	if err != nil {
		return false
	}
	for _, s := range strings.Fields(sigHeader) {
		if hmac.Equal([]byte(s), []byte(want)) {
			return true
		}
	}
	return false
}

// Notification is the webhook body.
type Notification struct {
	Type      string           `json:"type"`
	Timestamp time.Time        `json:"timestamp"`
	Data      NotificationData `json:"data"`
}

// Notification types.
const (
	TypeStateChanged = "alert.state_changed"
	TypeTest         = "alert.test"
)

// NotificationData describes the rule and the transition.
type NotificationData struct {
	RuleID     string     `json:"rule_id"`
	RuleName   string     `json:"rule_name"`
	Kind       Kind       `json:"kind"`
	Service    string     `json:"service,omitempty"`
	SpanName   string     `json:"span_name,omitempty"`
	LogQuery   string     `json:"log_query,omitempty"`
	Comparator Comparator `json:"comparator"`
	Threshold  float64    `json:"threshold"`
	Unit       string     `json:"unit"`
	WindowS    int        `json:"window_s"`
	Severity   Severity   `json:"severity"`
	FromState  State      `json:"from_state"`
	ToState    State      `json:"to_state"`
	// Value is null when the window had no data.
	Value           *float64 `json:"value"`
	ExampleTraceIDs []string `json:"example_trace_ids"`
	// TraceURLs is set when APP_URL is configured.
	TraceURLs []string `json:"trace_urls,omitempty"`
}

// DeliveryResult is the outcome of one attempt.
type DeliveryResult struct {
	StatusCode int // 0 when no response arrived
	Err        error
}

// OK reports a 2xx response.
func (r DeliveryResult) OK() bool { return r.Err == nil && r.StatusCode >= 200 && r.StatusCode < 300 }

// Summary is a short description for the delivery record. It never
// contains the response body, which is not ours to store.
func (r DeliveryResult) Summary() string {
	if r.Err != nil {
		s := r.Err.Error()
		if len(s) > 300 {
			s = s[:300]
		}
		return s
	}
	return "HTTP " + strconv.Itoa(r.StatusCode)
}

// Send posts body to url with Standard Webhooks headers. The response body
// is read (bounded) and discarded so the connection can be reused.
func Send(ctx context.Context, client *http.Client, url, secret, msgID string, now time.Time, body []byte) DeliveryResult {
	sig, err := Sign(secret, msgID, now, body)
	if err != nil {
		return DeliveryResult{Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return DeliveryResult{Err: fmt.Errorf("build request: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Spanlens-Webhooks/1")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", sig)
	resp, err := client.Do(req)
	if err != nil {
		return DeliveryResult{Err: err}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return DeliveryResult{StatusCode: resp.StatusCode}
}

// retrySchedule is the wait before each retry after a failed attempt.
// Attempt 1 is immediate; after the last entry the delivery is failed.
var retrySchedule = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
}

// MaxAttempts is the number of sends before a delivery is marked failed.
var MaxAttempts = len(retrySchedule) + 1

// NextAttempt returns when to retry after attempts failed sends, and false
// when no attempts remain.
func NextAttempt(attempts int, now time.Time) (time.Time, bool) {
	if attempts < 1 || attempts > len(retrySchedule) {
		return time.Time{}, false
	}
	return now.Add(retrySchedule[attempts-1]), true
}
