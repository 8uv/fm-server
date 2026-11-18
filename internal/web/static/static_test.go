package static_test

import (
	"strings"
	"testing"

	"fm/internal/web"
	"fm/internal/web/static"
)

// Guards against shipping a binary with a missing or empty stylesheet (for example if
// app.css was never built): the server would otherwise only fail on its first page view.
func TestEmbeddedAssetsLoad(t *testing.T) {
	s, err := web.NewStatic(static.FS)
	if err != nil {
		t.Fatal(err)
	}
	a, err := web.NewAssets(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.CSS, "/static/app.") || !strings.HasPrefix(a.HTMX, "/static/htmx.min.") {
		t.Errorf("unexpected asset URLs: %+v", a)
	}

	css, err := static.FS.ReadFile("app.css")
	if err != nil {
		t.Fatal(err)
	}
	// Spot-check classes the templates rely on, so a stale build is caught.
	for _, want := range []string{"max-w-3xl", "sm\\:table-cell", "prefers-color-scheme"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css is missing %q: run `just css`", want)
		}
	}
}
