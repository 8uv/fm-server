package scrobble

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// ErrUnauthorized is returned by a Store when a token doesn't match any user.
var ErrUnauthorized = errors.New("unauthorized")

// Recent is a scrobble as returned by the recent-listens endpoint.
type Recent struct {
	ArtistName  string    `json:"artist_name"`
	TrackName   string    `json:"track_name"`
	ReleaseName string    `json:"release_name,omitempty"`
	ListenedAt  time.Time `json:"listened_at"`
}

type User struct {
	ID int64
	Username string
}

// Store is everything the handlers need from the database. Keeping it as a small
// interface means the handlers can be tested without Postgres.
type Store interface {
	// UserByTokenHash returns ErrUnauthorized if no user has that token.
	UserByTokenHash(ctx context.Context, hash []byte) (User, error)
	// InsertScrobbles stores the scrobbles atomically and returns how many were new
	// (duplicates are skipped, not errors).
	InsertScrobbles(ctx context.Context, userID int64, s []Scrobble) (int, error)
	RecentScrobbles(ctx context.Context, userID int64, limit int) ([]Recent, error)
}

type Handler struct {
	store Store
	log   *slog.Logger
	now   func() time.Time
}

func NewHandler(store Store, log *slog.Logger) *Handler {
	return &Handler{store: store, log: log, now: time.Now}
}

// Register mounts the routes using Go 1.22+ method-aware patterns.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /1/submit-listens", h.submitListens)
	mux.HandleFunc("GET /1/validate-token", h.validateToken)
	mux.HandleFunc("GET /1/recent", h.recent)
}

// HashToken is how API tokens are stored: SHA-256, which is fine for long random
// tokens (unlike passwords, they don't need a slow hash).
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func tokenFromRequest(r *http.Request) string {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !(strings.EqualFold(scheme, "token") || strings.EqualFold(scheme, "bearer")) {
		return ""
	}
	return strings.TrimSpace(token)
}

// authenticate writes a 401 and returns false if the request has no valid token.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (User, bool) {
	token := tokenFromRequest(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "missing Authorization: Token <token> header")
		return User{}, false
	}
	user, err := h.store.UserByTokenHash(r.Context(), HashToken(token))
	if errors.Is(err, ErrUnauthorized) {
		writeError(w, http.StatusUnauthorized, "invalid token")
		return User{}, false
	}
	if err != nil {
		h.log.Error("token lookup failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return User{}, false
	}
	return user, true
}

func (h *Handler) submitListens(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authenticate(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	sub, err := Parse(r.Body, h.now())
	if err != nil {
		var tooBig *http.MaxBytesError
		var verr *ValidationError
		switch {
		case errors.As(err, &tooBig):
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		case errors.As(err, &verr):
			writeError(w, http.StatusBadRequest, verr.Msg)
		default:
			writeError(w, http.StatusBadRequest, "could not read request body")
		}
		return
	}

	inserted := 0
	if len(sub.Scrobbles) > 0 {
		inserted, err = h.store.InsertScrobbles(r.Context(), user.ID, sub.Scrobbles)
		if err != nil {
			h.log.Error("insert scrobbles failed", "err", err, "user_id", user.ID)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	h.log.Info("submit-listens", "user_id", user.ID, "type", sub.Type,
		"received", len(sub.Scrobbles), "inserted", inserted)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) validateToken(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": 200, "message": "Token valid.", "valid": true, "user_name": user.Username})
}

func (h *Handler) recent(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	items, err := h.store.RecentScrobbles(r.Context(), user.ID, 20)
	if err != nil {
		h.log.Error("recent scrobbles failed", "err", err, "user_id", user.ID)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"listens": items})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"code": status, "error": msg})
}
