package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
)

// MaxJSONBody bounds control-plane request bodies. OTLP ingest has its own,
// per-tenant limit; this one only protects the JSON API.
const MaxJSONBody = 1 << 20 // 1 MiB

// DecodeJSON reads one JSON object from the request into dst. It rejects
// unknown fields, trailing data, the wrong content type and bodies over
// MaxJSONBody, returning a *Problem the caller can write directly.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) *Problem {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || mt != "application/json" {
			return &Problem{Type: "/problems/unsupported-media-type", Title: "Unsupported media type",
				Status: http.StatusUnsupportedMediaType, Detail: "send Content-Type: application/json"}
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxJSONBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.As(err, &maxErr):
			return PayloadTooLarge(fmt.Sprintf("request body must be at most %d bytes", MaxJSONBody))
		case errors.Is(err, io.EOF):
			return BadRequest("request body is empty")
		case errors.As(err, &syntaxErr):
			return BadRequest(fmt.Sprintf("malformed JSON at byte %d", syntaxErr.Offset))
		case errors.As(err, &typeErr):
			return Validation(FieldError{Field: typeErr.Field, Message: "has the wrong type"})
		default:
			// Unknown-field errors from DisallowUnknownFields land here.
			return BadRequest(err.Error())
		}
	}
	if dec.More() {
		return BadRequest("request body must contain a single JSON object")
	}
	return nil
}

// WriteJSON renders v with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("write json response", slog.Any("err", err))
	}
}

// HandlerFunc is an http.HandlerFunc that returns an error. Returning a
// *Problem renders it; any other error is logged and rendered as a 500 so
// internal details never reach the client.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// Handle adapts a HandlerFunc to http.Handler.
func Handle(log *slog.Logger, h HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := h(w, r)
		if err == nil {
			return
		}
		var p *Problem
		if errors.As(err, &p) {
			WriteProblem(w, r, p)
			return
		}
		log.ErrorContext(r.Context(), "request failed",
			slog.String("request_id", RequestIDFrom(r.Context())),
			slog.String("method", r.Method), slog.String("path", r.URL.Path),
			slog.Any("err", err))
		WriteProblem(w, r, Internal())
	})
}
