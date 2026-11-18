package web

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

type currentUserContextKey struct{}

// WithCurrentUser adds the authenticated web user to a request context.
func WithCurrentUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, currentUserContextKey{}, user)
}

// CurrentUser returns the authenticated web user, if authentication middleware
// found a valid session for this request.
func CurrentUser(ctx context.Context) (User, bool) {
	user, ok := ctx.Value(currentUserContextKey{}).(User)
	return user, ok
}

// SecurityHeaders sets a strict baseline. The CSP allows only same-origin resources:
// no inline scripts or styles, which is why htmx's indicator styles are disabled in
// the layout and why the CSS is a separate file.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the real writer (flushing, deadlines).
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Logging logs one line per request. It logs the path only, never the query string.
func Logging(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r)
		log.Info("request",
			"method", r.Method, "path", r.URL.Path,
			"status", rec.status, "dur", time.Since(start))
	})
}
