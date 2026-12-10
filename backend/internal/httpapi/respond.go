package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

// Error codes are part of the API contract (see docs/api.md).
const (
	CodeInvalidRequest          = "invalid_request"
	CodeNotFound                = "not_found"
	CodeQuoteExpired            = "quote_expired"
	CodeUpstreamFailure         = "upstream_failure"
	CodeNotConfigured           = "not_configured"
	CodeInternal                = "internal_error"
	CodeTransactionRejected     = "transaction_rejected"
	CodeUnauthorized            = "unauthorized"
	CodeForbidden               = "forbidden"
	CodeRateLimited             = "rate_limited"
	CodeNoRoute                 = "no_route"
	CodeAcknowledgementRequired = "acknowledgement_required"
	CodeQuoteChanged            = "quote_changed"
)

// APIError is the single error shape every endpoint returns:
//
//	{"error": {"code": "invalid_request", "message": "..."}}
type APIError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

func badRequest(msg string) *APIError {
	return &APIError{Status: http.StatusBadRequest, Code: CodeInvalidRequest, Message: msg}
}

func notFound(msg string) *APIError {
	return &APIError{Status: http.StatusNotFound, Code: CodeNotFound, Message: msg}
}

// handlerFunc lets handlers return errors; writeError maps them to responses.
type handlerFunc func(w http.ResponseWriter, r *http.Request) error

func (s *Server) handle(h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			s.writeError(w, r, err)
		}
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		// Never leak internal error details to clients; log them instead.
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		apiErr = &APIError{Status: http.StatusInternalServerError, Code: CodeInternal, Message: "internal server error"}
	} else if apiErr.Status >= 500 {
		s.log.Warn("request failed", "method", r.Method, "path", r.URL.Path, "code", apiErr.Code, "err", apiErr.Message)
	}
	writeJSON(w, apiErr.Status, map[string]any{"error": apiErr})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Default().Warn("write response", "err", err)
	}
}

const maxBodyBytes = 64 << 10

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return badRequest("invalid JSON body: " + err.Error())
	}
	return nil
}
