package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "db unreachable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	})
	st := store.New(pool)
	scrobble.NewHandler(st, log).Register(mux)

	// Frontend: hashed static assets plus the server-rendered pages.
	staticFiles, err := web.NewStatic(static.FS)
	if err != nil {
		return err
	}
	assets, err := web.NewAssets(staticFiles)
	if err != nil {
		return err
	}
	mux.Handle("GET /static/", staticFiles)
	web.NewHandler(web.Config{
		Store:  st,
		Assets: assets,
		Log:    log,
		Views: web.Views{
			Profile: func(p web.ProfilePage) web.Component { return views.ProfilePage(p) },
			Rows:    func(r web.ScrobbleRows) web.Component { return views.ScrobbleRows(r) },
		},
	}).Register(mux)

	srv := &http.Server{
		Addr:              getenv("ADDR", ":8080"),
		Handler:           web.Logging(log, web.SecurityHeaders(mux)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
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
