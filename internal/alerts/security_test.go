package alerts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// The example from the Standard Webhooks specification's test suite.
func TestSignMatchesStandardWebhooksVector(t *testing.T) {
	// Published test vector, not a credential.
	secret := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"                                                                 // gitleaks:allow
	got, err := Sign(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", time.Unix(1614265330, 0), []byte(`{"test": 2432232314}`)) // gitleaks:allow
	if err != nil {
		t.Fatal(err)
	}
	if want := "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="; got != want {
		t.Fatalf("signature = %s, want %s", got, want)
	}
}

func TestVerify(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"type":"alert.test"}`)
	ts := time.Unix(1_800_000_000, 0)
	sig, _ := Sign(secret, "msg_1", ts, body)
	tsh := "1800000000"
	if !Verify(secret, "msg_1", tsh, "v0,bogus "+sig, body, ts, 5*time.Minute) {
		t.Error("valid signature among several was rejected")
	}
	if Verify(secret, "msg_1", tsh, sig, []byte(`{"type":"alert.tampered"}`), ts, 5*time.Minute) {
		t.Error("a modified body verified")
	}
	if Verify(secret, "msg_2", tsh, sig, body, ts, 5*time.Minute) {
		t.Error("a different message id verified")
	}
	if Verify(secret, "msg_1", tsh, sig, body, ts.Add(6*time.Minute), 5*time.Minute) {
		t.Error("a stale timestamp verified (replay)")
	}
	other, _ := GenerateSecret()
	if Verify(other, "msg_1", tsh, sig, body, ts, 5*time.Minute) {
		t.Error("another secret verified")
	}
}

func TestGenerateSecretFormat(t *testing.T) {
	s, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, SecretPrefix) {
		t.Fatalf("secret %q lacks prefix", s)
	}
	if k, err := secretKey(s); err != nil || len(k) != 32 {
		t.Fatalf("key len %d, err %v", len(k), err)
	}
	if _, err := secretKey("whsec_c2hvcnQ="); err == nil {
		t.Error("a 5-byte key was accepted")
	}
}

func TestBox(t *testing.T) {
	box, err := NewBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	tenantA, tenantB := []byte("tenant-a"), []byte("tenant-b")
	sealed, err := box.Seal([]byte("whsec_secret"), tenantA)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("whsec_secret")) {
		t.Fatal("ciphertext contains the plaintext")
	}
	got, err := box.Open(sealed, tenantA)
	if err != nil || string(got) != "whsec_secret" {
		t.Fatalf("open = %q, %v", got, err)
	}
	if _, err := box.Open(sealed, tenantB); !errors.Is(err, ErrUndecryptable) {
		t.Error("ciphertext opened for another tenant")
	}
	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 1
	if _, err := box.Open(tampered, tenantA); !errors.Is(err, ErrUndecryptable) {
		t.Error("tampered ciphertext opened")
	}
	again, _ := box.Seal([]byte("whsec_secret"), tenantA)
	if bytes.Equal(again, sealed) {
		t.Error("two seals of the same secret are identical; the nonce is not random")
	}
	if _, err := NewBox([]byte("short")); err == nil {
		t.Error("a short key was accepted")
	}
}

func TestBlocked(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "0.0.0.0",
		"100.64.0.1", "224.0.0.1", "255.255.255.255", "::1", "fe80::1", "fc00::1", "::ffff:10.0.0.1",
		"64:ff9b::a00:1", "2002:a00:1::1", "198.18.0.1",
	}
	for _, a := range blocked {
		if !Blocked(netip.MustParseAddr(a)) {
			t.Errorf("%s is not blocked", a)
		}
	}
	for _, a := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if Blocked(netip.MustParseAddr(a)) {
			t.Errorf("%s is blocked", a)
		}
	}
}

func TestCheckWebhookURL(t *testing.T) {
	bad := []string{
		"ftp://example.com/hook", "http://example.com/hook", "https://user:pw@example.com/hook",
		"https://localhost/hook", "https://api.localhost/hook", "https://metadata.google.internal/x",
		"https://127.0.0.1/hook", "https://[::1]/hook", "https://169.254.169.254/latest", "/relative",
		"https://example.com/hook#frag",
	}
	for _, u := range bad {
		if CheckWebhookURL(u, false) == nil {
			t.Errorf("%s was accepted", u)
		}
	}
	for _, u := range []string{"https://hooks.example.com/services/T0/B0/x", "https://203.0.114.10:8443/hook"} {
		if err := CheckWebhookURL(u, false); err != nil {
			t.Errorf("%s rejected: %v", u, err)
		}
	}
	if err := CheckWebhookURL("http://localhost:9000/hook", true); err != nil {
		t.Errorf("development mode rejected localhost: %v", err)
	}
}

func TestMaskURL(t *testing.T) {
	cases := map[string]string{
		"https://hooks.slack.com/services/T0/B0/secret": "https://hooks.slack.com/…",
		"https://example.com":                           "https://example.com",
		"https://example.com/?token=abc":                "https://example.com/…",
		"::not a url":                                   "…",
	}
	for in, want := range cases {
		if got := MaskURL(in); got != want {
			t.Errorf("MaskURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// The dial-time check is the real SSRF control: the test server listens on
// loopback, so the production client must refuse to connect to it even
// though nothing about the URL string is suspicious to a parser.
func TestClientRefusesInternalAddressAtDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request reached an internal address")
	}))
	defer srv.Close()
	secret, _ := GenerateSecret()
	res := Send(context.Background(), NewHTTPClient(2*time.Second, false), srv.URL, secret, "msg", time.Now(), []byte("{}"))
	if !errors.Is(res.Err, ErrBlockedAddress) {
		t.Fatalf("err = %v, want ErrBlockedAddress", res.Err)
	}
}

func TestSendSignsAndDoesNotFollowRedirects(t *testing.T) {
	secret, _ := GenerateSecret()
	var got http.Header
	var body []byte
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("redirect was followed")
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		body, _ = io.ReadAll(r.Body)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, target.URL, http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	client := NewHTTPClient(2*time.Second, true)
	now := time.Now()
	res := Send(context.Background(), client, srv.URL+"/hook", secret, "msg_42", now, []byte(`{"a":1}`))
	if !res.OK() || res.StatusCode != http.StatusNoContent {
		t.Fatalf("result = %+v", res)
	}
	if got.Get("webhook-id") != "msg_42" || got.Get("Content-Type") != "application/json" {
		t.Fatalf("headers = %v", got)
	}
	if !Verify(secret, "msg_42", got.Get("webhook-timestamp"), got.Get("webhook-signature"), body, now, time.Minute) {
		t.Fatal("receiver could not verify the signature")
	}
	res = Send(context.Background(), client, srv.URL+"/redirect", secret, "msg_43", now, []byte(`{}`))
	if res.OK() || res.StatusCode != http.StatusFound {
		t.Fatalf("redirect result = %+v, want a failed 302", res)
	}
}

func TestNextAttempt(t *testing.T) {
	now := t0
	next, ok := NextAttempt(1, now)
	if !ok || next.Sub(now) != 30*time.Second {
		t.Fatalf("after 1 failure: %v %v", next.Sub(now), ok)
	}
	if _, ok := NextAttempt(MaxAttempts, now); ok {
		t.Fatal("a retry was scheduled after the last attempt")
	}
	if _, ok := NextAttempt(MaxAttempts-1, now); !ok {
		t.Fatal("no retry before the last attempt")
	}
}
