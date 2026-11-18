package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/alexedwards/scs/v2"

	"fm/internal/web"
)

const (
	sessionUserIDKey  = "user_id"
	sessionEpochKey   = "session_epoch"
	maxUsernameLength = 64
	minPasswordLength = 8
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrUsernameTaken      = errors.New("username already taken")
	ErrNotAuthenticated   = errors.New("not authenticated")
)

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	SessionEpoch int64
}

type Store interface {
	CreateAuthUser(ctx context.Context, username, passwordHash string) (User, error)
	AuthUserByUsername(ctx context.Context, username string) (User, error)
	AuthUserBySession(ctx context.Context, userID, sessionEpoch int64) (User, error)
}

type Page struct {
	Mode   string
	Error  string
	Assets web.Assets
}

type Views struct {
	Login  func(Page) web.Component
	Signup func(Page) web.Component
}

type Config struct {
	Store    Store
	Sessions *scs.SessionManager
	Hasher   *Hasher
	Views    Views
	Assets   web.Assets
	Log      *slog.Logger
}

type Handler struct {
	store    Store
	sessions *scs.SessionManager
	hasher   *Hasher
	views    Views
	assets   web.Assets
	log      *slog.Logger
}

func NewHandler(c Config) *Handler {
	return &Handler{
		store: c.Store, sessions: c.Sessions, hasher: c.Hasher,
		views: c.Views, assets: c.Assets, log: c.Log,
	}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /login", h.loginGet)
	mux.HandleFunc("POST /login", h.loginPost)
	mux.HandleFunc("GET /signup", h.signupGet)
	mux.HandleFunc("POST /signup", h.signupPost)
	mux.HandleFunc("POST /logout", h.logout)
}

func (h *Handler) loginGet(w http.ResponseWriter, r *http.Request) {
	if user, err := h.CurrentUser(r); err == nil {
		http.Redirect(w, r, "/u/"+user.Username, http.StatusSeeOther)
		return
	}
	h.render(w, r, h.views.Login(Page{Mode: "login", Assets: h.assets}), http.StatusOK)
}

func (h *Handler) loginPost(w http.ResponseWriter, r *http.Request) {
	username, password, err := formCredentials(r)
	if err != nil {
		h.render(w, r, h.views.Login(Page{Mode: "login", Error: err.Error(), Assets: h.assets}), http.StatusBadRequest)
		return
	}

	user, err := h.store.AuthUserByUsername(r.Context(), username)
	if err != nil {
		h.render(w, r, h.views.Login(Page{Mode: "login", Error: "Invalid username or password.", Assets: h.assets}), http.StatusUnauthorized)
		return
	}
	valid, err := h.hasher.Verify(r.Context(), password, user.PasswordHash)
	if err != nil || !valid {
		h.render(w, r, h.views.Login(Page{Mode: "login", Error: "Invalid username or password.", Assets: h.assets}), http.StatusUnauthorized)
		return
	}

	h.sessions.RenewToken(r.Context())
	h.sessions.Put(r.Context(), sessionUserIDKey, user.ID)
	h.sessions.Put(r.Context(), sessionEpochKey, user.SessionEpoch)
	http.Redirect(w, r, "/u/"+user.Username, http.StatusSeeOther)
}

func (h *Handler) signupGet(w http.ResponseWriter, r *http.Request) {
	if user, err := h.CurrentUser(r); err == nil {
		http.Redirect(w, r, "/u/"+user.Username, http.StatusSeeOther)
		return
	}
	h.render(w, r, h.views.Signup(Page{Mode: "signup", Assets: h.assets}), http.StatusOK)
}

func (h *Handler) signupPost(w http.ResponseWriter, r *http.Request) {
	username, password, err := formCredentials(r)
	if err != nil {
		h.render(w, r, h.views.Signup(Page{Mode: "signup", Error: err.Error(), Assets: h.assets}), http.StatusBadRequest)
		return
	}

	passwordHash, err := h.hasher.Hash(r.Context(), password)
	if err != nil {
		h.log.Error("password hash failed", "err", err)
		h.render(w, r, h.views.Signup(Page{Mode: "signup", Error: "Could not create account.", Assets: h.assets}), http.StatusInternalServerError)
		return
	}
	user, err := h.store.CreateAuthUser(r.Context(), username, passwordHash)
	if errors.Is(err, ErrUsernameTaken) {
		h.render(w, r, h.views.Signup(Page{Mode: "signup", Error: "That username is already taken.", Assets: h.assets}), http.StatusConflict)
		return
	}
	if err != nil {
		h.log.Error("create auth user failed", "err", err)
		h.render(w, r, h.views.Signup(Page{Mode: "signup", Error: "Could not create account.", Assets: h.assets}), http.StatusInternalServerError)
		return
	}

	h.sessions.RenewToken(r.Context())
	h.sessions.Put(r.Context(), sessionUserIDKey, user.ID)
	h.sessions.Put(r.Context(), sessionEpochKey, user.SessionEpoch)
	http.Redirect(w, r, "/u/"+user.Username, http.StatusSeeOther)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	h.sessions.Destroy(r.Context())
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// Middleware makes the authenticated user available through web.CurrentUser.
// Anonymous requests are left unchanged; they are not redirected or rejected.
func (h *Handler) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, err := h.CurrentUser(r)
		if err == nil {
			ctx := web.WithCurrentUser(r.Context(), web.User{ID: user.ID, Username: user.Username})
			r = r.WithContext(ctx)
		} else if !errors.Is(err, ErrNotAuthenticated) {
			h.log.Error("current user lookup failed", "err", err)
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) CurrentUser(r *http.Request) (User, error) {
	userID, ok := h.sessions.Get(r.Context(), sessionUserIDKey).(int64)
	if !ok {
		return User{}, ErrNotAuthenticated
	}
	sessionEpoch, ok := h.sessions.Get(r.Context(), sessionEpochKey).(int64)
	if !ok {
		return User{}, ErrNotAuthenticated
	}
	return h.store.AuthUserBySession(r.Context(), userID, sessionEpoch)
}

func formCredentials(r *http.Request) (string, string, error) {
	if err := r.ParseForm(); err != nil {
		return "", "", errors.New("Invalid form.")
	}
	username := strings.TrimSpace(r.Form.Get("username"))
	password := r.Form.Get("password")
	if len(username) < 3 || len(username) > maxUsernameLength {
		return "", "", errors.New("Username must be between 3 and 64 characters.")
	}
	if strings.ContainsAny(username, "/?#") {
		return "", "", errors.New("Username may not contain /, ?, or #.")
	}
	if len(password) < minPasswordLength {
		return "", "", errors.New("Password must be at least 8 characters.")
	}
	return username, password, nil
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, c web.Component, status int) {
	var buf strings.Builder
	if err := c.Render(r.Context(), &buf); err != nil {
		h.log.Error("auth render failed", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(buf.String()))
}
