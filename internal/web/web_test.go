package web

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

var testNow = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

// ---- cursor ----

func TestCursorRoundTrip(t *testing.T) {
	c := Cursor{ListenedAt: time.UnixMicro(1731800000123456).UTC(), ID: 42}
	if got := c.String(); got != "1731800000123456-42" {
		t.Fatalf("String() = %q", got)
	}
	back, err := ParseCursor(c.String())
	if err != nil {
		t.Fatal(err)
	}
	if !back.ListenedAt.Equal(c.ListenedAt) || back.ID != c.ID {
		t.Fatalf("round trip: got %+v, want %+v", back, c)
	}
}

func TestParseCursorRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "abc", "1-", "-5", "1-x", "x-1", "0-1", "5-0", "5--3", "1.5-2"} {
		if _, err := ParseCursor(s); err == nil {
			t.Errorf("ParseCursor(%q) succeeded, want error", s)
		}
	}
}

// ---- relative time ----

func TestRelativeTime(t *testing.T) {
	tests := []struct {
		ago  time.Duration
		want string
	}{
		{-time.Minute, "just now"}, // clock skew: slightly in the future
		{30 * time.Second, "just now"},
		{time.Minute, "1 minute ago"},
		{59 * time.Minute, "59 minutes ago"},
		{time.Hour, "1 hour ago"},
		{5 * time.Hour, "5 hours ago"},
		{24 * time.Hour, "1 day ago"},
		{29 * 24 * time.Hour, "29 days ago"},
		{60 * 24 * time.Hour, testNow.Add(-60 * 24 * time.Hour).Format("2 Jan 2006")},
	}
	for _, tc := range tests {
		if got := RelativeTime(testNow, testNow.Add(-tc.ago)); got != tc.want {
			t.Errorf("ago=%v: got %q, want %q", tc.ago, got, tc.want)
		}
	}
}

// ---- handler ----

// fakeStore mimics the database's keyset semantics: newest first by (listened_at, id),
// strictly older than the cursor.
type fakeStore struct {
	users map[string]User
	rows  map[int64][]Scrobble // sorted newest first
}

func newFakeStore() *fakeStore {
	return &fakeStore{users: map[string]User{}, rows: map[int64][]Scrobble{}}
}

// addUser creates n scrobbles for a user. Every 3 share a timestamp, so pagination
// has to cope with ties.
func (f *fakeStore) addUser(id int64, name string, n int) {
	f.users[name] = User{ID: id, Username: name}
	var rows []Scrobble
	for i := 1; i <= n; i++ {
		rows = append(rows, Scrobble{
			ID:         int64(i),
			Artist:     "artist",
			Track:      fmt.Sprintf("t%d", i),
			ListenedAt: testNow.Add(-time.Duration(i/3) * time.Minute),
		})
	}
	sort.Slice(rows, func(a, b int) bool {
		if !rows[a].ListenedAt.Equal(rows[b].ListenedAt) {
			return rows[a].ListenedAt.After(rows[b].ListenedAt)
		}
		return rows[a].ID > rows[b].ID
	})
	f.rows[id] = rows
}

func (f *fakeStore) UserByUsername(_ context.Context, name string) (User, error) {
	if u, ok := f.users[name]; ok {
		return u, nil
	}
	return User{}, ErrNotFound
}

func (f *fakeStore) ScrobblesPage(_ context.Context, uid int64, before *Cursor, limit int) ([]Scrobble, error) {
	var out []Scrobble
	for _, r := range f.rows[uid] {
		if before != nil {
			older := r.ListenedAt.Before(before.ListenedAt) ||
				(r.ListenedAt.Equal(before.ListenedAt) && r.ID < before.ID)
			if !older {
				continue
			}
		}
		out = append(out, r)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// textComponent is a trivial stand-in for a templ component, so these tests exercise
// the handler logic without needing generated code.
type textComponent func(io.Writer) error

func (f textComponent) Render(_ context.Context, w io.Writer) error { return f(w) }

func testViews() Views {
	rows := func(w io.Writer, r ScrobbleRows) {
		for _, it := range r.Items {
			fmt.Fprintf(w, "ROW %s|%s\n", it.Track, it.Ago)
		}
		if r.NextURL != "" {
			fmt.Fprintf(w, "NEXT %s\n", r.NextURL)
		}
	}
	return Views{
		Profile: func(p ProfilePage) Component {
			return textComponent(func(w io.Writer) error {
				fmt.Fprintf(w, "PAGE %s css=%s\n", p.Username, p.Assets.CSS)
				rows(w, p.Rows)
				return nil
			})
		},
		Rows: func(r ScrobbleRows) Component {
			return textComponent(func(w io.Writer) error {
				fmt.Fprintln(w, "FRAGMENT")
				rows(w, r)
				return nil
			})
		},
	}
}

func newTestMux(t *testing.T, st Store) http.Handler {
	t.Helper()
	h := NewHandler(Config{
		Store:  st,
		Views:  testViews(),
		Assets: Assets{CSS: "/static/app.test.css", HTMX: "/static/htmx.test.js"},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	h.now = func() time.Time { return testNow }
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

type result struct {
	code    int
	body    string
	headers http.Header
}

func get(t *testing.T, h http.Handler, target string, hx bool) result {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return result{rec.Code, rec.Body.String(), rec.Header()}
}

func (r result) tracks() []string {
	var out []string
	for _, line := range strings.Split(r.body, "\n") {
		if rest, ok := strings.CutPrefix(line, "ROW "); ok {
			out = append(out, strings.SplitN(rest, "|", 2)[0])
		}
	}
	return out
}

func (r result) next() string {
	for _, line := range strings.Split(r.body, "\n") {
		if rest, ok := strings.CutPrefix(line, "NEXT "); ok {
			return rest
		}
	}
	return ""
}

func TestProfilePaginatesWithoutGapsOrRepeats(t *testing.T) {
	st := newFakeStore()
	st.addUser(1, "alice", 120)
	h := newTestMux(t, st)

	var all []string
	var pageSizes []int
	target, hx := "/u/alice", false
	for i := 0; target != ""; i++ {
		if i > 10 {
			t.Fatal("pagination did not terminate")
		}
		res := get(t, h, target, hx)
		if res.code != http.StatusOK {
			t.Fatalf("%s: status %d", target, res.code)
		}
		if i == 0 && !strings.HasPrefix(res.body, "PAGE alice css=/static/app.test.css") {
			t.Fatalf("first request should be the full page, got %q", res.body)
		}
		if i > 0 && !strings.HasPrefix(res.body, "FRAGMENT") {
			t.Fatalf("htmx follow-up should be a fragment, got %q", res.body)
		}
		got := res.tracks()
		pageSizes = append(pageSizes, len(got))
		all = append(all, got...)
		target, hx = res.next(), true
	}

	if fmt.Sprint(pageSizes) != "[50 50 20]" {
		t.Errorf("page sizes = %v, want [50 50 20]", pageSizes)
	}
	seen := map[string]bool{}
	for _, tr := range all {
		if seen[tr] {
			t.Errorf("track %s appeared twice", tr)
		}
		seen[tr] = true
	}
	if len(seen) != 120 {
		t.Errorf("saw %d distinct tracks, want 120", len(seen))
	}
	// In the fixture a higher i is older, and ties (i/3 equal) break by higher id first.
	// So the newest row is t2 (t1 shares its timestamp) and the oldest is t120.
	if all[0] != "t2" || all[1] != "t1" || all[len(all)-1] != "t120" {
		t.Errorf("order: starts %s,%s ends %s; want t2,t1 ... t120", all[0], all[1], all[len(all)-1])
	}
}

func TestNoNextLinkWhenExactlyOnePage(t *testing.T) {
	for _, tc := range []struct {
		n        int
		wantNext bool
	}{{0, false}, {PageSize, false}, {PageSize + 1, true}} {
		st := newFakeStore()
		st.addUser(1, "alice", tc.n)
		res := get(t, newTestMux(t, st), "/u/alice", false)
		if got := res.next() != ""; got != tc.wantNext {
			t.Errorf("n=%d: has next link = %v, want %v", tc.n, got, tc.wantNext)
		}
	}
}

func TestFragmentOnlyForHTMXWithCursor(t *testing.T) {
	st := newFakeStore()
	st.addUser(1, "alice", 120)
	h := newTestMux(t, st)

	// htmx request for the first page (no cursor) must still get a full page.
	if res := get(t, h, "/u/alice", true); !strings.HasPrefix(res.body, "PAGE") {
		t.Errorf("htmx without cursor: got %q, want full page", res.body)
	}

	cursor := get(t, h, "/u/alice", false).next()

	// Plain browser request with a cursor (the no-JS "Older scrobbles" link): full page.
	if res := get(t, h, cursor, false); !strings.HasPrefix(res.body, "PAGE") {
		t.Errorf("no-JS cursor request: got %q, want full page", res.body)
	}

	// htmx history restore needs the full page too.
	req := httptest.NewRequest(http.MethodGet, cursor, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-History-Restore-Request", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.HasPrefix(rec.Body.String(), "PAGE") {
		t.Errorf("history restore: got %q, want full page", rec.Body.String())
	}

	// Both representations share a URL, so caches must be told to vary.
	if got := get(t, h, "/u/alice", false).headers.Get("Vary"); got != "HX-Request" {
		t.Errorf("Vary = %q, want HX-Request", got)
	}
}

func TestProfileErrors(t *testing.T) {
	st := newFakeStore()
	st.addUser(1, "alice", 3)
	h := newTestMux(t, st)

	tests := []struct {
		name   string
		target string
		want   int
	}{
		{"unknown user", "/u/nobody", http.StatusNotFound},
		{"overlong username", "/u/" + strings.Repeat("a", maxUsernameLen+1), http.StatusNotFound},
		{"bad cursor", "/u/alice?before=nonsense", http.StatusBadRequest},
		{"ok", "/u/alice", http.StatusOK},
	}
	for _, tc := range tests {
		if got := get(t, h, tc.target, false).code; got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestNextURLEscapesUsername(t *testing.T) {
	st := newFakeStore()
	st.addUser(1, "a b?c", PageSize+5)
	h := newTestMux(t, st)

	res := get(t, h, "/u/a%20b%3Fc", false)
	if res.code != http.StatusOK {
		t.Fatalf("status %d", res.code)
	}
	if next := res.next(); !strings.HasPrefix(next, "/u/a%20b%3Fc?before=") {
		t.Fatalf("next URL %q does not escape the username", next)
	}
	// And the escaped URL actually works when followed.
	if res2 := get(t, h, res.next(), true); res2.code != http.StatusOK || !strings.HasPrefix(res2.body, "FRAGMENT") {
		t.Errorf("following escaped next URL: %d %q", res2.code, res2.body)
	}
}

type failingComponent struct{}

func (failingComponent) Render(context.Context, io.Writer) error { return fmt.Errorf("boom") }

func TestRenderFailureIsA500NotAPartialPage(t *testing.T) {
	st := newFakeStore()
	st.addUser(1, "alice", 3)
	h := NewHandler(Config{
		Store: st,
		Views: Views{
			Profile: func(ProfilePage) Component {
				return textComponent(func(w io.Writer) error {
					io.WriteString(w, "<html>half a page")
					return fmt.Errorf("boom")
				})
			},
			Rows: func(ScrobbleRows) Component { return failingComponent{} },
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	mux := http.NewServeMux()
	h.Register(mux)

	res := get(t, mux, "/u/alice", false)
	if res.code != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", res.code)
	}
	if strings.Contains(res.body, "half a page") {
		t.Errorf("partial output leaked to the client: %q", res.body)
	}
}

// ---- static files ----

func newTestStatic(t *testing.T, files map[string]string) *Static {
	t.Helper()
	m := fstest.MapFS{}
	for name, data := range files {
		m[name] = &fstest.MapFile{Data: []byte(data)}
	}
	s, err := NewStatic(fs.FS(m))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStaticHashedNamesTrackContent(t *testing.T) {
	a := newTestStatic(t, map[string]string{"app.css": "body{}", "htmx.min.js": "x"})
	b := newTestStatic(t, map[string]string{"app.css": "body{}", "htmx.min.js": "x"})
	c := newTestStatic(t, map[string]string{"app.css": "body{color:red}", "htmx.min.js": "x"})

	ua, _ := a.URL("app.css")
	ub, _ := b.URL("app.css")
	uc, _ := c.URL("app.css")
	if ua != ub {
		t.Errorf("same content gave different URLs: %s vs %s", ua, ub)
	}
	if ua == uc {
		t.Errorf("changed content kept the same URL: %s", ua)
	}
	if !strings.HasPrefix(ua, "/static/app.") || !strings.HasSuffix(ua, ".css") {
		t.Errorf("unexpected URL shape %q", ua)
	}
	if uj, _ := a.URL("htmx.min.js"); !strings.HasSuffix(uj, ".js") || !strings.HasPrefix(uj, "/static/htmx.min.") {
		t.Errorf("unexpected URL shape %q", uj)
	}
}

func TestStaticServing(t *testing.T) {
	s := newTestStatic(t, map[string]string{"app.css": "body{}", "htmx.min.js": "x"})
	url, _ := s.URL("app.css")

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "body{}" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age=31536000") {
		t.Errorf("Cache-Control = %q", cc)
	}

	// Conditional request: same ETag gets a 304 with no body.
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	rec2 := httptest.NewRecorder()
	s.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusNotModified || rec2.Body.Len() != 0 {
		t.Errorf("conditional: got %d with %d body bytes", rec2.Code, rec2.Body.Len())
	}

	for _, bad := range []string{"/static/app.css", "/static/", "/static/../go.mod", "/static/nope.12345678.css"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404 (only hashed names are served)", bad, rec.Code)
		}
	}
}

func TestNewAssetsFailsLoudlyWhenAFileIsMissing(t *testing.T) {
	s := newTestStatic(t, map[string]string{"htmx.min.js": "x"})
	if _, err := NewAssets(s); err == nil || !strings.Contains(err.Error(), "app.css") {
		t.Errorf("want an error naming app.css, got %v", err)
	}
	s = newTestStatic(t, map[string]string{"app.css": "x"})
	if _, err := NewAssets(s); err == nil || !strings.Contains(err.Error(), "htmx") {
		t.Errorf("want an error naming htmx, got %v", err)
	}
}

// ---- middleware ----

func TestSecurityHeaders(t *testing.T) {
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff")
	}
	if rec.Code != http.StatusTeapot {
		t.Errorf("inner handler's status was lost: %d", rec.Code)
	}
}

func TestLoggingRecordsStatusAndPathButNotQuery(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	h := Logging(log, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/u/x?before=123-4", nil))

	out := buf.String()
	if !strings.Contains(out, "status=404") || !strings.Contains(out, "path=/u/x") {
		t.Errorf("log line missing status/path: %s", out)
	}
	if strings.Contains(out, "before=") {
		t.Errorf("query string leaked into logs: %s", out)
	}
}
