// Package httpx holds the HTTP plumbing shared by Spanlens binaries:
// RFC 9457 errors, JSON helpers, middleware, health endpoints and a server
// runner that drains on SIGTERM.
package httpx

import (
	"encoding/json"
	"net/http"
)

// ProblemContentType is the media type defined by RFC 9457.
const ProblemContentType = "application/problem+json"

// FieldError points at one invalid input field.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Problem is an RFC 9457 problem details object. Type is a URI reference;
// Spanlens uses relative references under /problems/ so clients can switch on
// them without parsing Title or Detail.
type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Detail    string       `json:"detail,omitempty"`
	Instance  string       `json:"instance,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
	Errors    []FieldError `json:"errors,omitempty"`
}

func (p *Problem) Error() string {
	if p.Detail != "" {
		return p.Title + ": " + p.Detail
	}
	return p.Title
}

// Common problems. Handlers return these (or wrap them with a Detail) and
// WriteError renders them.
func BadRequest(detail string) *Problem {
	return &Problem{Type: "/problems/bad-request", Title: "Bad request", Status: http.StatusBadRequest, Detail: detail}
}

func Validation(errs ...FieldError) *Problem {
	return &Problem{Type: "/problems/validation", Title: "Invalid input", Status: http.StatusUnprocessableEntity, Errors: errs}
}

// BadParams reports invalid query parameters (400) with per-field errors.
func BadParams(errs ...FieldError) *Problem {
	return &Problem{Type: "/problems/bad-request", Title: "Invalid query parameters", Status: http.StatusBadRequest, Errors: errs}
}

// QueryLimit reports a query that hit a server-side resource limit.
func QueryLimit(detail string) *Problem {
	return &Problem{Type: "/problems/query-limit", Title: "Query too expensive", Status: http.StatusUnprocessableEntity, Detail: detail}
}

func Unauthorized(detail string) *Problem {
	return &Problem{Type: "/problems/unauthorized", Title: "Unauthorized", Status: http.StatusUnauthorized, Detail: detail}
}

func Forbidden(detail string) *Problem {
	return &Problem{Type: "/problems/forbidden", Title: "Forbidden", Status: http.StatusForbidden, Detail: detail}
}

func NotFound(detail string) *Problem {
	return &Problem{Type: "/problems/not-found", Title: "Not found", Status: http.StatusNotFound, Detail: detail}
}

func Conflict(detail string) *Problem {
	return &Problem{Type: "/problems/conflict", Title: "Conflict", Status: http.StatusConflict, Detail: detail}
}

func PayloadTooLarge(detail string) *Problem {
	return &Problem{Type: "/problems/payload-too-large", Title: "Payload too large", Status: http.StatusRequestEntityTooLarge, Detail: detail}
}

func Internal() *Problem {
	return &Problem{Type: "/problems/internal", Title: "Internal server error", Status: http.StatusInternalServerError,
		Detail: "Something went wrong on our side. Quote the request ID if you report it."}
}

func Unavailable(detail string) *Problem {
	return &Problem{Type: "/problems/unavailable", Title: "Service unavailable", Status: http.StatusServiceUnavailable, Detail: detail}
}

// WriteProblem renders p, filling in the request ID and instance.
func WriteProblem(w http.ResponseWriter, r *http.Request, p *Problem) {
	out := *p
	if out.RequestID == "" {
		out.RequestID = RequestIDFrom(r.Context())
	}
	if out.Instance == "" {
		out.Instance = r.URL.Path
	}
	w.Header().Set("Content-Type", ProblemContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(out.Status)
	_ = json.NewEncoder(w).Encode(out)
}
