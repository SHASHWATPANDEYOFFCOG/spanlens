package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"spanlens/internal/pgstore"
)

// Store is what the account service needs from the control-plane database.
type Store interface {
	pgstore.Querier
	InTx(ctx context.Context, fn func(q pgstore.Querier) error) error
}

// Errors the HTTP layer maps to responses. They deliberately do not say
// whether an email exists.
var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrEmailTaken         = errors.New("an account with this email already exists")
	ErrInvalidRefresh     = errors.New("session expired or revoked")
	ErrNoTenant           = errors.New("user is not a member of that workspace")
)

// InputError is a validation failure on one field.
type InputError struct {
	Field   string
	Message string
}

func (e *InputError) Error() string { return e.Field + ": " + e.Message }

// Session is the result of a successful signup, login or refresh.
type Session struct {
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string
	RefreshExpiresAt time.Time
	UserID           uuid.UUID
	Email            string
	TenantID         uuid.UUID
	TenantName       string
	TenantSlug       string
	Role             Role
}

// Service implements account and session operations.
type Service struct {
	store      Store
	tokens     *TokenIssuer
	refreshTTL time.Duration
	argon      Argon2Params
	dummyHash  string // verified when the email is unknown, so timing does not reveal it
	now        func() time.Time
}

// NewService builds the account service.
func NewService(store Store, tokens *TokenIssuer, refreshTTL time.Duration, argon Argon2Params) (*Service, error) {
	dummy, err := HashPassword("spanlens-timing-equaliser", argon)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, tokens: tokens, refreshTTL: refreshTTL, argon: argon, dummyHash: dummy, now: time.Now}, nil
}

// SignupInput creates a user and their first workspace (tenant).
type SignupInput struct {
	Email      string
	Password   string
	TenantName string
}

// Signup creates a user, a tenant with default settings, and an owner
// membership in one transaction, then starts a session.
func (s *Service) Signup(ctx context.Context, in SignupInput) (Session, error) {
	email, err := normaliseEmail(in.Email)
	if err != nil {
		return Session{}, err
	}
	if err := ValidatePassword(in.Password); err != nil {
		return Session{}, &InputError{Field: "password", Message: err.Error()}
	}
	name := strings.TrimSpace(in.TenantName)
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
		return Session{}, &InputError{Field: "tenant_name", Message: "must be 1 to 100 characters"}
	}
	hash, err := HashPassword(in.Password, s.argon)
	if err != nil {
		return Session{}, err
	}
	slug, err := tenantSlug(name)
	if err != nil {
		return Session{}, err
	}

	var sess Session
	err = s.store.InTx(ctx, func(q pgstore.Querier) error {
		user, err := q.CreateUser(ctx, pgstore.CreateUserParams{Email: email, PasswordHash: hash})
		if err != nil {
			if pgstore.IsUniqueViolation(err, "users_email_lower_key") {
				return ErrEmailTaken
			}
			return fmt.Errorf("create user: %w", err)
		}
		tenant, err := q.CreateTenant(ctx, pgstore.CreateTenantParams{Name: name, Slug: slug})
		if err != nil {
			return fmt.Errorf("create tenant: %w", err)
		}
		if err := q.CreateTenantDefaults(ctx, tenant.ID); err != nil {
			return fmt.Errorf("create tenant defaults: %w", err)
		}
		if err := q.CreateMembership(ctx, pgstore.CreateMembershipParams{TenantID: tenant.ID, UserID: user.ID, Role: string(RoleOwner)}); err != nil {
			return fmt.Errorf("create membership: %w", err)
		}
		if err := audit(ctx, q, &tenant.ID, &user.ID, "auth.signup", nil, nil); err != nil {
			return err
		}
		sess = Session{UserID: user.ID, Email: user.Email, TenantID: tenant.ID, TenantName: tenant.Name, TenantSlug: tenant.Slug, Role: RoleOwner}
		return s.startFamily(ctx, q, &sess)
	})
	if err != nil {
		return Session{}, err
	}
	return sess, nil
}

// LoginInput authenticates a user. TenantSlug picks a workspace; empty
// means the user's oldest membership.
type LoginInput struct {
	Email      string
	Password   string
	TenantSlug string
}

// Login checks the password and starts a new session (refresh family).
func (s *Service) Login(ctx context.Context, in LoginInput) (Session, error) {
	email := strings.TrimSpace(in.Email)
	user, err := s.store.GetUserByEmail(ctx, email)
	switch {
	case pgstore.IsNotFound(err):
		_, _ = VerifyPassword(in.Password, s.dummyHash)
		return Session{}, ErrInvalidCredentials
	case err != nil:
		return Session{}, fmt.Errorf("load user: %w", err)
	}
	ok, err := VerifyPassword(in.Password, user.PasswordHash)
	if err != nil {
		return Session{}, fmt.Errorf("verify password for user %s: %w", user.ID, err)
	}
	if !ok || user.DisabledAt != nil {
		return Session{}, ErrInvalidCredentials
	}

	m, err := s.membership(ctx, s.store, user.ID, in.TenantSlug)
	if err != nil {
		return Session{}, err
	}
	sess := Session{UserID: user.ID, Email: user.Email, TenantID: m.TenantID, TenantName: m.TenantName, TenantSlug: m.TenantSlug, Role: Role(m.Role)}
	err = s.store.InTx(ctx, func(q pgstore.Querier) error {
		if err := audit(ctx, q, &m.TenantID, &user.ID, "auth.login", nil, nil); err != nil {
			return err
		}
		return s.startFamily(ctx, q, &sess)
	})
	if err != nil {
		return Session{}, err
	}
	return sess, nil
}

// reuseGrace is how long after a refresh token was rotated a second use is
// treated as a harmless race (two browser tabs refreshing at once) rather
// than theft. Either way the second request gets no new token.
const reuseGrace = 10 * time.Second

// Refresh rotates a refresh token: the presented token is marked used and a
// new one from the same family is issued with a fresh access token. A token
// used again after reuseGrace revokes its whole family, which logs out both
// the legitimate user and whoever copied the token.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (Session, error) {
	if refreshToken == "" {
		return Session{}, ErrInvalidRefresh
	}
	hash := HashRefreshToken(refreshToken)
	var sess Session
	var revoked bool
	err := s.store.InTx(ctx, func(q pgstore.Querier) error {
		tok, err := q.GetRefreshTokenForUpdate(ctx, hash)
		if pgstore.IsNotFound(err) {
			return ErrInvalidRefresh
		}
		if err != nil {
			return fmt.Errorf("load refresh token: %w", err)
		}
		now := s.now()
		switch {
		case tok.RevokedAt != nil, !now.Before(tok.ExpiresAt):
			return ErrInvalidRefresh
		case tok.UsedAt != nil:
			if now.Sub(*tok.UsedAt) <= reuseGrace {
				return ErrInvalidRefresh
			}
			if err := q.RevokeRefreshFamily(ctx, tok.FamilyID); err != nil {
				return fmt.Errorf("revoke family: %w", err)
			}
			revoked = true
			return audit(ctx, q, &tok.TenantID, &tok.UserID, "auth.refresh_reuse_detected", nil, map[string]any{"family_id": tok.FamilyID})
		}

		user, err := q.GetUserByID(ctx, tok.UserID)
		if err != nil {
			return fmt.Errorf("load user: %w", err)
		}
		m, err := q.GetMembership(ctx, pgstore.GetMembershipParams{UserID: tok.UserID, TenantID: tok.TenantID})
		if user.DisabledAt != nil || pgstore.IsNotFound(err) {
			if err := q.RevokeRefreshFamily(ctx, tok.FamilyID); err != nil {
				return fmt.Errorf("revoke family: %w", err)
			}
			revoked = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("load membership: %w", err)
		}
		if err := q.MarkRefreshTokenUsed(ctx, tok.ID); err != nil {
			return fmt.Errorf("mark refresh token used: %w", err)
		}
		sess = Session{UserID: user.ID, Email: user.Email, TenantID: m.TenantID, TenantName: m.TenantName, TenantSlug: m.TenantSlug, Role: Role(m.Role)}
		return s.issue(ctx, q, tok.FamilyID, &sess)
	})
	if err != nil {
		return Session{}, err
	}
	if revoked {
		// The transaction committed the revocation; the caller still fails.
		return Session{}, ErrInvalidRefresh
	}
	return sess, nil
}

// Logout revokes the presented token's whole family. Unknown tokens are
// ignored so logout is idempotent.
func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	hash := HashRefreshToken(refreshToken)
	return s.store.InTx(ctx, func(q pgstore.Querier) error {
		tok, err := q.GetRefreshTokenForUpdate(ctx, hash)
		if pgstore.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load refresh token: %w", err)
		}
		if err := q.RevokeRefreshFamily(ctx, tok.FamilyID); err != nil {
			return fmt.Errorf("revoke family: %w", err)
		}
		return audit(ctx, q, &tok.TenantID, &tok.UserID, "auth.logout", nil, nil)
	})
}

type membershipRow struct {
	Role       string
	TenantID   uuid.UUID
	TenantName string
	TenantSlug string
}

func (s *Service) membership(ctx context.Context, q pgstore.Querier, userID uuid.UUID, slug string) (membershipRow, error) {
	var (
		m   membershipRow
		err error
	)
	if slug = strings.TrimSpace(slug); slug != "" {
		var r pgstore.GetMembershipBySlugRow
		r, err = q.GetMembershipBySlug(ctx, pgstore.GetMembershipBySlugParams{UserID: userID, Slug: slug})
		m = membershipRow(r)
	} else {
		var r pgstore.GetFirstMembershipRow
		r, err = q.GetFirstMembership(ctx, userID)
		m = membershipRow(r)
	}
	if pgstore.IsNotFound(err) {
		return m, ErrNoTenant
	}
	if err != nil {
		return m, fmt.Errorf("load membership: %w", err)
	}
	return m, nil
}

func (s *Service) startFamily(ctx context.Context, q pgstore.Querier, sess *Session) error {
	family, err := uuid.NewV7()
	if err != nil {
		return err
	}
	return s.issue(ctx, q, family, sess)
}

// issue stores a new refresh token in family and signs an access token.
func (s *Service) issue(ctx context.Context, q pgstore.Querier, family uuid.UUID, sess *Session) error {
	token, hash, err := NewRefreshToken()
	if err != nil {
		return err
	}
	exp := s.now().Add(s.refreshTTL)
	if err := q.CreateRefreshToken(ctx, pgstore.CreateRefreshTokenParams{
		FamilyID: family, UserID: sess.UserID, TenantID: sess.TenantID, TokenHash: hash, ExpiresAt: exp,
	}); err != nil {
		return fmt.Errorf("store refresh token: %w", err)
	}
	access, accessExp, err := s.tokens.Issue(sess.UserID, sess.TenantID, sess.Role)
	if err != nil {
		return err
	}
	sess.AccessToken, sess.AccessExpiresAt = access, accessExp
	sess.RefreshToken, sess.RefreshExpiresAt = token, exp
	return nil
}

func audit(ctx context.Context, q pgstore.Querier, tenant, actor *uuid.UUID, action string, target *string, meta map[string]any) error {
	raw := []byte("{}")
	if meta != nil {
		var err error
		if raw, err = json.Marshal(meta); err != nil {
			return fmt.Errorf("encode audit metadata: %w", err)
		}
	}
	if err := q.InsertAudit(ctx, pgstore.InsertAuditParams{TenantID: tenant, ActorUserID: actor, Action: action, Target: target, Metadata: raw}); err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return nil
}

// Audit lets other packages write audit entries with the same format.
func Audit(ctx context.Context, q pgstore.Querier, tenant, actor *uuid.UUID, action string, target *string, meta map[string]any) error {
	return audit(ctx, q, tenant, actor, action, target, meta)
}

func normaliseEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 || !strings.Contains(email[strings.LastIndexByte(email, '@'):], ".") {
		return "", &InputError{Field: "email", Message: "must be a valid email address"}
	}
	return email, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// tenantSlug derives a URL-safe slug from the name plus a random suffix, so
// two workspaces called "Acme" never collide.
func tenantSlug(name string) (string, error) {
	base := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(base) > 40 {
		base = strings.TrimRight(base[:40], "-")
	}
	if base == "" {
		base = "workspace"
	}
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base + "-" + hex.EncodeToString(b[:]), nil
}
