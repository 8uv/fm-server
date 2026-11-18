package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/alexedwards/scs/pgxstore"
	"github.com/alexedwards/scs/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"fm/internal/auth"
	"fm/internal/scrobble"
	"fm/internal/store"
	"fm/internal/web"
	"fm/internal/web/static"
	"fm/internal/web/views"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)

	pool, err := pgxpool.New(ctx, getenv("DATABASE_URL",
		"postgres://admin:admin@localhost:5432/fm?sslmode=disable"))
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return err
	}

	sm := scs.New()
	sm.Store = pgxstore.New(pool)
	sm.Lifetime = 30 * 24 * time.Hour
	sm.Cookie.Name = "session"
	sm.Cookie.HttpOnly = true
	sm.Cookie.SameSite = http.SameSiteLaxMode
	sm.Cookie.Secure, err = strconv.ParseBool(getenv("COOKIE_SECURE", "false"))
	if err != nil {
		return errors.New("COOKIE_SECURE must be a boolean")
	}

	muxAPI := http.NewServeMux()
	muxAPI.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "db unreachable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	})
	st := store.New(pool)
	scrobble.NewHandler(st, log).Register(muxAPI)

	muxWeb := http.NewServeMux()

	// Frontend: hashed static assets plus the server-rendered pages.
	staticFiles, err := web.NewStatic(static.FS)
	if err != nil {
		return err
	}
	assets, err := web.NewAssets(staticFiles)
	if err != nil {
		return err
	}
	muxWeb.Handle("GET /static/", staticFiles)
	web.NewHandler(web.Config{
		Store:  st,
		Assets: assets,
		Log:    log,
		Views: web.Views{
			Profile: func(p web.ProfilePage) web.Component { return views.ProfilePage(p) },
			Rows:    func(r web.ScrobbleRows) web.Component { return views.ScrobbleRows(r) },
		},
	}).Register(muxWeb)

	hasher, err := auth.NewHasher(4)
	if err != nil {
		return err
	}
	authHandler := auth.NewHandler(auth.Config{
		Store:    st,
		Sessions: sm,
		Hasher:   hasher,
		Assets:   assets,
		Log:      log,
		Views: auth.Views{
			Login:  func(p auth.Page) web.Component { return views.AuthPage(p) },
			Signup: func(p auth.Page) web.Component { return views.AuthPage(p) },
		},
	})
	authHandler.Register(muxWeb)

	srvWeb := &http.Server{
		Addr:              getenv("ADDR_WEB", ":8000"),
		Handler:           sm.LoadAndSave(authHandler.Middleware(web.Logging(log, web.SecurityHeaders(muxWeb)))),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	srvAPI := &http.Server{
		Addr:              getenv("ADDR", ":8080"),
		Handler:           muxAPI,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening_api", "addr", srvAPI.Addr)
		errCh <- srvAPI.ListenAndServe()
	}()
	go func() {
		log.Info("listening_web", "addr", srvWeb.Addr)
		errCh <- srvWeb.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srvAPI.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		if err := srvWeb.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
