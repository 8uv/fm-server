package auth

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"

	"fm/internal/web"
)

type fakeAuthStore struct {
	user *User
}

func (s *fakeAuthStore) CreateAuthUser(_ context.Context, username, passwordHash string) (User, error) {
	if s.user != nil && s.user.Username == username {
		return User{}, ErrUsernameTaken
	}
	s.user = &User{ID: 7, Username: username, PasswordHash: passwordHash, SessionEpoch: 2}
	return *s.user, nil
}

func (s *fakeAuthStore) AuthUserByUsername(_ context.Context, username string) (User, error) {
	if s.user == nil || s.user.Username != username {
		return User{}, ErrInvalidCredentials
	}
	return *s.user, nil
}

func (s *fakeAuthStore) AuthUserBySession(_ context.Context, userID, sessionEpoch int64) (User, error) {
	if s.user == nil || s.user.ID != userID || s.user.SessionEpoch != sessionEpoch {
		return User{}, ErrNotAuthenticated
	}
	return *s.user, nil
}

type testComponent string

func (c testComponent) Render(_ context.Context, w io.Writer) error {
	_, err := io.WriteString(w, string(c))
	return err
}

func testAuthHandler(t *testing.T, store Store) (*Handler, *scs.SessionManager) {
	t.Helper()
	sm := scs.New()
	sm.Store = memstore.New()
	sm.Cookie.Secure = false
	hasher, err := NewHasher(2)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Config{
		Store: store, Sessions: sm, Hasher: hasher,
		Assets: web.Assets{CSS: "/static/app.css", HTMX: "/static/htmx.js"},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Views: Views{
			Login:  func(Page) web.Component { return testComponent("login") },
			Signup: func(Page) web.Component { return testComponent("signup") },
		},
	})
	return h, sm
}

func TestSignupCreatesSessionAndRedirects(t *testing.T) {
	store := &fakeAuthStore{}
	h, sm := testAuthHandler(t, store)
	mux := http.NewServeMux()
	h.Register(mux)
	handler := sm.LoadAndSave(mux)

	form := url.Values{"username": {"alice"}, "password": {"correct horse battery staple"}}
	req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if rec.Header().Get("Location") != "/u/alice" {
		t.Fatalf("location = %q, want /u/alice", rec.Header().Get("Location"))
	}
	if store.user == nil || store.user.PasswordHash == "" {
		t.Fatal("signup did not store a password hash")
	}
}

func TestLoginRejectsInvalidPassword(t *testing.T) {
	store := &fakeAuthStore{}
	h, sm := testAuthHandler(t, store)
	hash, err := h.hasher.Hash(context.Background(), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	store.user = &User{ID: 7, Username: "alice", PasswordHash: hash, SessionEpoch: 2}

	mux := http.NewServeMux()
	h.Register(mux)
	handler := sm.LoadAndSave(mux)
	form := url.Values{"username": {"alice"}, "password": {"wrong-pass"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestMiddlewareAddsLoggedInUserToContext(t *testing.T) {
	store := &fakeAuthStore{}
	h, sm := testAuthHandler(t, store)

	hash, err := h.hasher.Hash(context.Background(), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	store.user = &User{ID: 7, Username: "alice", PasswordHash: hash, SessionEpoch: 2}

	mux := http.NewServeMux()
	h.Register(mux)

	protected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := web.CurrentUser(r.Context())
		if !ok {
			http.Error(w, "missing user", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(user.Username))
	})
	mux.Handle("/protected", protected)
	handler := sm.LoadAndSave(h.Middleware(mux))

	form := url.Values{"username": {"alice"}, "password": {"correct horse"}}
	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)

	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("login did not set a session cookie")
	}

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.AddCookie(cookies[0])
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec.Body.String() != "alice" {
		t.Fatalf("body = %q, want alice", rec.Body.String())
	}
}
