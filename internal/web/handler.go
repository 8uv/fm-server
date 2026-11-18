// Package web holds the HTML-facing handlers, view models and middleware. It depends
// only on the standard library: the templ views live in internal/web/views and are
// plugged in through Views, so everything here can be built and tested without
// running `templ generate`.
package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	// PageSize is how many scrobbles one page or htmx fragment shows.
	PageSize       = 50
	maxUsernameLen = 64
)

// ErrNotFound is returned by a Store when the requested user doesn't exist.
var ErrNotFound = errors.New("not found")

// Domain types the handlers work with.

type User struct {
	ID       int64
	Username string
}

type Scrobble struct {
	ID         int64
	Artist     string
	Track      string
	Release    string
	ListenedAt time.Time
}

// Store is everything these handlers need from the database.
type Store interface {
	// UserByUsername returns ErrNotFound if there is no such user.
	UserByUsername(ctx context.Context, username string) (User, error)
	// ScrobblesPage returns up to limit scrobbles, newest first, strictly older than
	// before (or from the newest when before is nil).
	ScrobblesPage(ctx context.Context, userID int64, before *Cursor, limit int) ([]Scrobble, error)
}

// View models: exactly what the templates need, already formatted. Templates stay
// free of logic, which keeps them easy to read and swap.

// Assets holds the content-hashed URLs of the static files the layout links to.
type Assets struct {
	CSS  string
	HTMX string
}

type ScrobbleItem struct {
	Artist  string
	Track   string
	Release string
	Ago     string // "5 minutes ago"
	ISO     string // machine-readable, for <time datetime>
	Full    string // full UTC timestamp, shown on hover
}

type ScrobbleRows struct {
	Items   []ScrobbleItem
	NextURL string // empty when there are no older scrobbles
}

type ProfilePage struct {
	Username string
	Rows     ScrobbleRows
	Assets   Assets
}

// Component is anything that can render itself; templ.Component satisfies it.
type Component interface {
	Render(ctx context.Context, w io.Writer) error
}

// Views connects the handlers to the templates. main wires in the templ functions.
type Views struct {
	Profile func(ProfilePage) Component  // full page
	Rows    func(ScrobbleRows) Component // htmx fragment: just the table rows
}

type Config struct {
	Store  Store
	Views  Views
	Assets Assets
	Log    *slog.Logger
}

type Handler struct {
	store  Store
	views  Views
	assets Assets
	log    *slog.Logger
	now    func() time.Time
}

func NewHandler(c Config) *Handler {
	return &Handler{store: c.Store, views: c.Views, assets: c.Assets, log: c.Log, now: time.Now}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /u/{username}", h.profile)
}

func (h *Handler) profile(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	if username == "" || len(username) > maxUsernameLen {
		http.NotFound(w, r)
		return
	}

	var before *Cursor
	if v := r.URL.Query().Get("before"); v != "" {
		c, err := ParseCursor(v)
		if err != nil {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		before = &c
	}

	user, err := h.store.UserByUsername(r.Context(), username)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.fail(w, "user lookup failed", err)
		return
	}

	// Ask for one extra row. If it comes back there is a next page, and we never
	// show a "load more" that leads to an empty page.
	rows, err := h.store.ScrobblesPage(r.Context(), user.ID, before, PageSize+1)
	if err != nil {
		h.fail(w, "scrobble page failed", err)
		return
	}
	hasMore := len(rows) > PageSize
	if hasMore {
		rows = rows[:PageSize]
	}

	vm := ScrobbleRows{Items: h.items(rows)}
	if hasMore {
		// The cursor is the last row actually shown, not the extra one we fetched.
		last := rows[len(rows)-1]
		vm.NextURL = profileURL(user.Username, &Cursor{ListenedAt: last.ListenedAt, ID: last.ID})
	}

	// One handler serves both the full page and the htmx fragment, so the site still
	// works without JavaScript. Caches must not mix the two representations.
	w.Header().Set("Vary", "HX-Request")
	if wantsFragment(r) && before != nil {
		h.render(w, r, h.views.Rows(vm))
		return
	}
	h.render(w, r, h.views.Profile(ProfilePage{Username: user.Username, Rows: vm, Assets: h.assets}))
}

// wantsFragment reports whether the request came from htmx and expects just rows. A
// history-restore request (back button after a cache miss) needs the full page.
func wantsFragment(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" &&
		r.Header.Get("HX-History-Restore-Request") != "true"
}

func (h *Handler) items(rows []Scrobble) []ScrobbleItem {
	now := h.now()
	out := make([]ScrobbleItem, 0, len(rows))
	for _, s := range rows {
		at := s.ListenedAt.UTC()
		out = append(out, ScrobbleItem{
			Artist:  s.Artist,
			Track:   s.Track,
			Release: s.Release,
			Ago:     RelativeTime(now, at),
			ISO:     at.Format(time.RFC3339),
			Full:    at.Format("2 Jan 2006 15:04 UTC"),
		})
	}
	return out
}

func profileURL(username string, c *Cursor) string {
	u := "/u/" + url.PathEscape(username)
	if c != nil {
		u += "?before=" + c.String()
	}
	return u
}

// render buffers the whole page first, so a template error becomes a clean 500
// instead of a half-written 200.
func (h *Handler) render(w http.ResponseWriter, r *http.Request, c Component) {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		h.fail(w, "render failed", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) fail(w http.ResponseWriter, msg string, err error) {
	h.log.Error(msg, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
