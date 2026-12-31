package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// errorCode is a stable, machine-readable reason. Clients branch on these, so
// they are part of the API contract in a way that the human message is not:
// the message may be reworded, the code may not.
type errorCode string

const (
	codeInvalidParameter errorCode = "invalid_parameter"
	codeMissingParameter errorCode = "missing_parameter"
	codeUnknownStop      errorCode = "unknown_stop"
	codeOutsideCoverage  errorCode = "outside_coverage"
	codeNotReady         errorCode = "not_ready"
	codeTimeout          errorCode = "timeout"
	codeInternal         errorCode = "internal"
)

// apiError is the body of every non-2xx response.
type apiError struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    errorCode `json:"code"`
	Message string    `json:"message"`
	// Field names the query parameter at fault, when one is.
	Field string `json:"field,omitempty"`
	// RequestID lets a user quote one line of our logs back to us.
	RequestID string `json:"request_id,omitempty"`
}

func writeJSON(w http.ResponseWriter, log *slog.Logger, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		// The status line is already sent, so this cannot become a 500. Log it
		// and move on; a truncated body is what the client will see.
		log.Error("writing response body failed", "error", err)
	}
}

func writeError(w http.ResponseWriter, r *http.Request, log *slog.Logger, status int, code errorCode, msg, field string) {
	// This logs at WARN, which is the DEFAULT level -- no -v required. The
	// rejection messages embed what the caller sent, so an invalid coordinate
	// reached the log at full precision on the very path a user fumbling
	// their own location takes. The client still gets `msg` untouched below;
	// only the logged copy is coarsened. See redact.go.
	log.Warn("request rejected",
		"status", status,
		"code", string(code),
		"field", field,
		"query", redactQuery(r.URL.RawQuery),
		"detail", coarsenCoords(msg))
	writeJSON(w, log, status, apiError{Error: errorDetail{
		Code:      code,
		Message:   msg,
		Field:     field,
		RequestID: requestIDFrom(r.Context()),
	}})
}
