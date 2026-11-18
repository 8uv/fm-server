package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

// Static serves embedded files under content-hashed names (app.css becomes
// app.3f2a9c1b.css). The name changes whenever the content does, so browsers and CDNs
// can cache each file forever and a deploy still takes effect immediately.
type Static struct {
	byHashed map[string]*staticFile // "app.3f2a9c1b.css" -> file
	urls     map[string]string      // "app.css" -> "/static/app.3f2a9c1b.css"
}

type staticFile struct {
	data  []byte
	ctype string
	etag  string
}

// NewStatic reads every file in the root of fsys into memory (they are small) and
// computes their hashed names.
func NewStatic(fsys fs.FS) (*Static, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read static dir: %w", err)
	}
	s := &Static{byHashed: map[string]*staticFile{}, urls: map[string]string{}}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read static file %s: %w", name, err)
		}
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])[:8]
		ext := path.Ext(name)
		hashed := strings.TrimSuffix(name, ext) + "." + hash + ext

		ctype := mime.TypeByExtension(ext)
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		s.byHashed[hashed] = &staticFile{data: data, ctype: ctype, etag: `"` + hash + `"`}
		s.urls[name] = "/static/" + hashed
	}
	return s, nil
}

// URL returns the hashed URL for a logical file name such as "app.css".
func (s *Static) URL(name string) (string, bool) {
	u, ok := s.urls[name]
	return u, ok
}

// NewAssets looks up the files the layout needs, failing loudly at startup (not on
// the first page view) if one is missing.
func NewAssets(s *Static) (Assets, error) {
	css, ok := s.URL("app.css")
	if !ok {
		return Assets{}, fmt.Errorf("static/app.css is missing: run `just css`")
	}
	htmx, ok := s.URL("htmx.min.js")
	if !ok {
		return Assets{}, fmt.Errorf("static/htmx.min.js is missing")
	}
	return Assets{CSS: css, HTMX: htmx}, nil
}

// ServeHTTP expects to be mounted at "GET /static/". Lookup is by exact map key, so
// there is no path traversal to worry about.
func (s *Static) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := s.byHashed[path.Base(r.URL.Path)]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.ctype)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("ETag", f.etag)
	// ServeContent handles If-None-Match (304), HEAD and Range for us.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.data))
}
