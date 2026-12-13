package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"spanlens/internal/httpx"
)

// RefreshCookie holds the refresh token. It is HttpOnly (scripts cannot read
// it), SameSite=Strict and scoped to the auth routes, so it is only ever sent
// to /api/v1/auth/*.
const RefreshCookie = "sl_refresh"

const refreshCookiePath = "/api/v1/auth"

// Handlers serves /api/v1/auth/*.
type Handlers struct {
	svc            *Service
	log            *slog.Logger
	secureCookies  bool
	allowedOrigins []string
}

// NewHandlers builds the auth HTTP handlers.
func NewHandlers(svc *Service, log *slog.Logger, secureCookies bool, allowedOrigins []string) *Handlers {
	return &Handlers{svc: svc, log: log, secureCookies: secureCookies, allowedOrigins: allowedOrigins}
}

// Register adds the auth routes to mux.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/auth/signup", httpx.Handle(h.log, h.signup))
	mux.Handle("POST /api/v1/auth/login", httpx.Handle(h.log, h.login))
	mux.Handle("POST /api/v1/auth/refresh", httpx.Handle(h.log, h.refresh))
	mux.Handle("POST /api/v1/auth/logout", httpx.Handle(h.log, h.logout))
}

type sessionResponse struct {
	AccessToken string     `json:"access_token"`
	TokenType   string     `json:"token_type"`
	ExpiresAt   time.Time  `json:"expires_at"`
	User        userBody   `json:"user"`
	Tenant      tenantBody `json:"tenant"`
	Role        Role       `json:"role"`
}

type userBody struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type tenantBody struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

func (h *Handlers) writeSession(w http.ResponseWriter, status int, s Session) {
	//nolint:gosec // G124: Secure is only false when SECURE_COOKIES=false for local http development.
	http.SetCookie(w, &http.Cookie{
		Name: RefreshCookie, Value: s.RefreshToken, Path: refreshCookiePath,
		Expires: s.RefreshExpiresAt, MaxAge: int(time.Until(s.RefreshExpiresAt).Seconds()),
		HttpOnly: true, Secure: h.secureCookies, SameSite: http.SameSiteStrictMode,
	})
	httpx.WriteJSON(w, status, sessionResponse{
		AccessToken: s.AccessToken, TokenType: "Bearer", ExpiresAt: s.AccessExpiresAt,
		User:   userBody{ID: s.UserID.String(), Email: s.Email},
		Tenant: tenantBody{ID: s.TenantID.String(), Name: s.TenantName, Slug: s.TenantSlug},
		Role:   s.Role,
	})
}

func (h *Handlers) clearCookie(w http.ResponseWriter) {
	//nolint:gosec // G124: Secure is only false when SECURE_COOKIES=false for local http development.
	http.SetCookie(w, &http.Cookie{
		Name: RefreshCookie, Value: "", Path: refreshCookiePath, MaxAge: -1,
		HttpOnly: true, Secure: h.secureCookies, SameSite: http.SameSiteStrictMode,
	})
}

// checkOrigin is the CSRF defence for cookie-authenticated endpoints. A
// browser always sends Origin on cross-site POSTs, so a request from another
// site is rejected. Requests without Origin (curl, server-side code) cannot
// carry the victim's cookie and are allowed.
func (h *Handlers) checkOrigin(r *http.Request) *httpx.Problem {
	origin := r.Header.Get("Origin")
	if origin == "" {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			return httpx.Forbidden("cross-site request rejected")
		}
		return nil
	}
	if slices.Contains(h.allowedOrigins, origin) {
		return nil
	}
	if u, err := url.Parse(origin); err == nil && u.Host == r.Host {
		return nil // same origin as the API itself
	}
	return httpx.Forbidden("origin " + origin + " is not allowed")
}

func (h *Handlers) mapError(err error) error {
	var in *InputError
	switch {
	case errors.As(err, &in):
		return httpx.Validation(httpx.FieldError{Field: in.Field, Message: in.Message})
	case errors.Is(err, ErrEmailTaken):
		return httpx.Conflict(err.Error())
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrNoTenant):
		return httpx.Unauthorized(ErrInvalidCredentials.Error())
	case errors.Is(err, ErrInvalidRefresh):
		return httpx.Unauthorized(err.Error())
	default:
		return err
	}
}

type signupRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	TenantName string `json:"tenant_name"`
}

func (h *Handlers) signup(w http.ResponseWriter, r *http.Request) error {
	if p := h.checkOrigin(r); p != nil {
		return p
	}
	var req signupRequest
	if p := httpx.DecodeJSON(w, r, &req); p != nil {
		return p
	}
	s, err := h.svc.Signup(r.Context(), SignupInput(req))
	if err != nil {
		return h.mapError(err)
	}
	h.writeSession(w, http.StatusCreated, s)
	return nil
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Tenant   string `json:"tenant,omitempty"`
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) error {
	if p := h.checkOrigin(r); p != nil {
		return p
	}
	var req loginRequest
	if p := httpx.DecodeJSON(w, r, &req); p != nil {
		return p
	}
	s, err := h.svc.Login(r.Context(), LoginInput{Email: req.Email, Password: req.Password, TenantSlug: req.Tenant})
	if err != nil {
		return h.mapError(err)
	}
	h.writeSession(w, http.StatusOK, s)
	return nil
}

func (h *Handlers) refresh(w http.ResponseWriter, r *http.Request) error {
	if p := h.checkOrigin(r); p != nil {
		return p
	}
	c, err := r.Cookie(RefreshCookie)
	if err != nil {
		return httpx.Unauthorized(ErrInvalidRefresh.Error())
	}
	s, err := h.svc.Refresh(r.Context(), c.Value)
	if err != nil {
		if errors.Is(err, ErrInvalidRefresh) {
			h.clearCookie(w)
		}
		return h.mapError(err)
	}
	h.writeSession(w, http.StatusOK, s)
	return nil
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) error {
	if p := h.checkOrigin(r); p != nil {
		return p
	}
	if c, err := r.Cookie(RefreshCookie); err == nil {
		if err := h.svc.Logout(r.Context(), c.Value); err != nil {
			return err
		}
	}
	h.clearCookie(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
