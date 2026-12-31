package api

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

type ctxKey int

const requestIDKey ctxKey = iota

var requestCounter atomic.Uint64

func requestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

// withRequestID tags each request so a log line and an error body can be tied
// together. A counter is enough: these ids only need to be unique within one
// process's logs, and a UUID would be a dependency for no gain.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strconv.FormatUint(requestCounter.Add(1), 36)
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, id)))
	})
}

// statusRecorder captures what was actually written, because the logger runs
// after the handler and http.ResponseWriter will not tell you otherwise.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

// withLogging emits one structured line per request.
func withLogging(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			if rec.status == 0 {
				rec.status = http.StatusOK
			}
			log.Info("request",
				"request_id", requestIDFrom(r.Context()),
				"method", r.Method,
				"path", r.URL.Path,
				// Redacted, not raw: see redact.go. A door-to-door query
				// carries the caller's position to the metre.
				"query", redactQuery(r.URL.RawQuery),
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", float64(time.Since(start).Microseconds())/1000.0,
			)
		})
	}
}

// withRecover turns a panic into a 500 rather than a dropped connection, and
// logs it with the request id so it can be found.
func withRecover(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					// The redacted query goes in deliberately. A panic line
					// carrying only a path is the hardest line in the system
					// to act on -- you know something crashed and nothing
					// about what triggered it. Redaction already makes the
					// query safe to keep, so there is no reason to withhold
					// the one field that would explain the crash.
					log.Error("panic serving request",
						"request_id", requestIDFrom(r.Context()),
						"path", r.URL.Path,
						"query", redactQuery(r.URL.RawQuery),
						"panic", rec)
					writeError(w, r, log, http.StatusInternalServerError,
						codeInternal, "internal error", "")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// withCORS allows a browser front end on another origin to call the API.
//
// It is OFF unless an origin is configured. The API is read-only, but a
// wide-open CORS policy is still a decision rather than a default, so Phase 7
// turns it on explicitly for its dev server.
func withCORS(origin string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if origin == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
