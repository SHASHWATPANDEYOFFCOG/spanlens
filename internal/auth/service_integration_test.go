//go:build integration

package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"spanlens/internal/pgstore"
	"spanlens/internal/testutil"
)

func newService(t *testing.T) (*Service, string) {
	t.Helper()
	dbURL := testutil.NewPostgres(t)
	store, err := pgstore.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	iss, err := NewTokenIssuer(testKey, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(store, iss, 24*time.Hour, testArgon)
	if err != nil {
		t.Fatal(err)
	}
	return svc, dbURL
}

func signup(t *testing.T, svc *Service, email string) Session {
	t.Helper()
	s, err := svc.Signup(t.Context(), SignupInput{Email: email, Password: "a long enough password", TenantName: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSignupCreatesTenantWithDefaults(t *testing.T) {
	svc, dbURL := newService(t)
	s := signup(t, svc, "dev@example.com")
	if s.Role != RoleOwner || s.AccessToken == "" || s.RefreshToken == "" || s.TenantSlug == "" {
		t.Fatalf("session = %+v", s)
	}
	if c, err := svc.tokens.Verify(s.AccessToken); err != nil || c.TenantID != s.TenantID {
		t.Fatalf("access token: claims=%+v err=%v", c, err)
	}
	conn, err := pgx.Connect(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	for _, table := range []string{"quotas", "retention_policies", "sampling_policies", "memberships"} {
		var n int
		if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE tenant_id = $1", s.TenantID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s has %d rows for the new tenant, want 1", table, n)
		}
	}
	var action string
	if err := conn.QueryRow(t.Context(), "SELECT action FROM audit_log WHERE tenant_id = $1", s.TenantID).Scan(&action); err != nil || action != "auth.signup" {
		t.Errorf("audit log: action=%q err=%v", action, err)
	}
}

func TestSignupRejectsDuplicateEmailCaseInsensitively(t *testing.T) {
	svc, _ := newService(t)
	signup(t, svc, "dev@example.com")
	_, err := svc.Signup(t.Context(), SignupInput{Email: "DEV@Example.com", Password: "another long password", TenantName: "Other"})
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("err = %v, want ErrEmailTaken", err)
	}
}

func TestLogin(t *testing.T) {
	svc, _ := newService(t)
	first := signup(t, svc, "dev@example.com")
	ctx := t.Context()

	s, err := svc.Login(ctx, LoginInput{Email: "Dev@Example.com", Password: "a long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	if s.TenantID != first.TenantID || s.Role != RoleOwner {
		t.Fatalf("login session = %+v", s)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: "dev@example.com", Password: "wrong password!!"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: err = %v", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: "nobody@example.com", Password: "a long enough password"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown email: err = %v", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: "dev@example.com", Password: "a long enough password", TenantSlug: "someone-elses"}); !errors.Is(err, ErrNoTenant) {
		t.Fatalf("foreign workspace: err = %v", err)
	}
}

func TestRefreshRotates(t *testing.T) {
	svc, _ := newService(t)
	s := signup(t, svc, "dev@example.com")

	next, err := svc.Refresh(t.Context(), s.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if next.RefreshToken == s.RefreshToken || next.AccessToken == "" {
		t.Fatal("refresh did not rotate the token")
	}
	// Reusing the old token right away (two tabs racing) fails but does not
	// revoke the family: the newer token still works.
	if _, err := svc.Refresh(t.Context(), s.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("immediate reuse: err = %v", err)
	}
	if _, err := svc.Refresh(t.Context(), next.RefreshToken); err != nil {
		t.Fatalf("token after a racing reuse should still work: %v", err)
	}
}

func TestRefreshReuseAfterGraceRevokesFamily(t *testing.T) {
	svc, _ := newService(t)
	s := signup(t, svc, "dev@example.com")
	next, err := svc.Refresh(t.Context(), s.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}

	// Someone replays the first token a minute later: theft.
	svc.now = func() time.Time { return time.Now().Add(time.Minute) }
	if _, err := svc.Refresh(t.Context(), s.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("replay: err = %v", err)
	}
	// The whole family is revoked, including the legitimate newer token.
	if _, err := svc.Refresh(t.Context(), next.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("token from a revoked family still works: %v", err)
	}
}

func TestRefreshRejectsExpired(t *testing.T) {
	svc, _ := newService(t)
	s := signup(t, svc, "dev@example.com")
	svc.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	if _, err := svc.Refresh(t.Context(), s.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("err = %v", err)
	}
}

func TestLogoutRevokesFamily(t *testing.T) {
	svc, _ := newService(t)
	s := signup(t, svc, "dev@example.com")
	if err := svc.Logout(t.Context(), s.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(t.Context(), s.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("refresh after logout: err = %v", err)
	}
	if err := svc.Logout(t.Context(), s.RefreshToken); err != nil {
		t.Fatalf("second logout should be a no-op: %v", err)
	}
}
