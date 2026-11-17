package scrobble

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 16, 21, 0, 0, 0, time.UTC)

func TestParse(t *testing.T) {
	past := testNow.Add(-time.Hour).Unix()
	future := testNow.Add(time.Hour * 3).Unix()

	tests := []struct {
		name      string
		body      string
		wantErr   string // substring; empty means success
		wantCount int
	}{
		{
			name:      "valid single",
			body:      fmt.Sprintf(`{"listen_type":"single","payload":[{"listened_at":%d,"track_metadata":{"artist_name":"Radiohead","track_name":"Weird Fishes","additional_info":{"duration_ms":318000,"extra":"ignored"}}}]}`, past),
			wantCount: 1,
		},
		{
			name:      "valid import with whitespace trimmed",
			body:      fmt.Sprintf(`{"listen_type":"import","payload":[{"listened_at":%d,"track_metadata":{"artist_name":"  A ","track_name":" B "}},{"listened_at":%d,"track_metadata":{"artist_name":"C","track_name":"D"}}]}`, past, past-300),
			wantCount: 2,
		},
		{
			name:      "playing_now needs no timestamp and stores nothing",
			body:      `{"listen_type":"playing_now","payload":[{"track_metadata":{"artist_name":"A","track_name":"B"}}]}`,
			wantCount: 0,
		},
		{
			name:    "missing artist",
			body:    fmt.Sprintf(`{"listen_type":"single","payload":[{"listened_at":%d,"track_metadata":{"artist_name":"  ","track_name":"B"}}]}`, past),
			wantErr: "artist_name is required",
		},
		{
			name:    "future timestamp",
			body:    fmt.Sprintf(`{"listen_type":"single","payload":[{"listened_at":%d,"track_metadata":{"artist_name":"A","track_name":"B"}}]}`, future),
			wantErr: "in the future",
		},
		{
			name:    "missing timestamp",
			body:    `{"listen_type":"single","payload":[{"track_metadata":{"artist_name":"A","track_name":"B"}}]}`,
			wantErr: "listened_at is required",
		},
		{
			name:    "single with two items",
			body:    `{"listen_type":"single","payload":[{},{}]}`,
			wantErr: "exactly one",
		},
		{
			name:    "unknown type",
			body:    `{"listen_type":"bogus","payload":[]}`,
			wantErr: "unknown listen_type",
		},
		{
			name:    "bad json",
			body:    `{"listen_type":`,
			wantErr: "invalid JSON",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := Parse(strings.NewReader(tc.body), testNow)
			if tc.wantErr != "" {
				var verr *ValidationError
				if !errors.As(err, &verr) || !strings.Contains(verr.Msg, tc.wantErr) {
					t.Fatalf("want validation error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(sub.Scrobbles) != tc.wantCount {
				t.Fatalf("got %d scrobbles, want %d", len(sub.Scrobbles), tc.wantCount)
			}
		})
	}
}

func TestParseNormalises(t *testing.T) {
	body := fmt.Sprintf(`{"listen_type":"single","payload":[{"listened_at":%d,"track_metadata":{"artist_name":"  A ","track_name":" B ","additional_info":{"duration":200}}}]}`, testNow.Add(-time.Minute).Unix())
	sub, err := Parse(strings.NewReader(body), testNow)
	if err != nil {
		t.Fatal(err)
	}
	s := sub.Scrobbles[0]
	if s.ArtistName != "A" || s.TrackName != "B" {
		t.Errorf("names not trimmed: %q %q", s.ArtistName, s.TrackName)
	}
	if s.Duration != 200*time.Second {
		t.Errorf("duration from seconds: got %v", s.Duration)
	}
}

// fakeStore is an in-memory Store that applies the same dedupe rule as the database.
type fakeStore struct {
	tokens map[string]int64 // hex-free: keyed by string(hash)
	seen   map[string]bool
}

func newFakeStore(token string, userID int64) *fakeStore {
	return &fakeStore{
		tokens: map[string]int64{string(HashToken(token)): userID},
		seen:   map[string]bool{},
	}
}

func (f *fakeStore) UserByTokenHash(_ context.Context, h []byte) (User, error) {
	if _, ok := f.tokens[string(h)]; ok {
		return User{}, nil
	}
	return User{ID: 0, Username: "qa"}, ErrUnauthorized
}

func (f *fakeStore) InsertScrobbles(_ context.Context, uid int64, items []Scrobble) (int, error) {
	n := 0
	for _, s := range items {
		k := fmt.Sprint(uid, s.ListenedAt.Unix(), s.ArtistName, s.TrackName)
		if !f.seen[k] {
			f.seen[k] = true
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) RecentScrobbles(context.Context, int64, int) ([]Recent, error) { return nil, nil }

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	h := NewHandler(newFakeStore("secret", 1), slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.now = func() time.Time { return testNow }
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/1/submit-listens", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Token "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestSubmitListensHTTP(t *testing.T) {
	srv := newTestServer(t)
	body := fmt.Sprintf(`{"listen_type":"single","payload":[{"listened_at":%d,"track_metadata":{"artist_name":"A","track_name":"B"}}]}`, testNow.Add(-time.Minute).Unix())

	if got := post(t, srv.URL, "", body).StatusCode; got != http.StatusUnauthorized {
		t.Errorf("no token: got %d, want 401", got)
	}
	if got := post(t, srv.URL, "wrong", body).StatusCode; got != http.StatusUnauthorized {
		t.Errorf("bad token: got %d, want 401", got)
	}
	if got := post(t, srv.URL, "secret", body).StatusCode; got != http.StatusOK {
		t.Errorf("valid submit: got %d, want 200", got)
	}
	// Re-submitting the same listen is accepted (idempotent), not an error.
	if got := post(t, srv.URL, "secret", body).StatusCode; got != http.StatusOK {
		t.Errorf("duplicate submit: got %d, want 200", got)
	}
	if got := post(t, srv.URL, "secret", `{"listen_type":"nope"}`).StatusCode; got != http.StatusBadRequest {
		t.Errorf("bad payload: got %d, want 400", got)
	}
}

func TestBodyTooLarge(t *testing.T) {
	srv := newTestServer(t)
	huge := `{"listen_type":"import","payload":[],"pad":"` + strings.Repeat("x", MaxBodyBytes) + `"}`
	if got := post(t, srv.URL, "secret", huge).StatusCode; got != http.StatusRequestEntityTooLarge {
		t.Errorf("got %d, want 413", got)
	}
}
