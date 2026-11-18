// Package store adapts the sqlc-generated queries (internal/db) to the interfaces the
// rest of the app uses. Run `sqlc generate` before building.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"fm/internal/auth"
	"fm/internal/db"
	"fm/internal/scrobble"
	"fm/internal/web"
)

type Store struct {
	pool *pgxpool.Pool
	q    *db.Queries
}

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: db.New(pool)}
}

func (s *Store) UserByTokenHash(ctx context.Context, hash []byte) (scrobble.User, error) {
	row, err := s.q.GetUserByTokenHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return scrobble.User{}, scrobble.ErrUnauthorized
	}
	if err != nil {
		return scrobble.User{}, err
	}
	return scrobble.User{ID: row.ID, Username: row.Username}, err
}

func (s *Store) InsertScrobbles(ctx context.Context, userID int64, items []scrobble.Scrobble) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	q := s.q.WithTx(tx)
	inserted := 0
	for _, it := range items {
		n, err := q.InsertScrobble(ctx, db.InsertScrobbleParams{
			UserID:      userID,
			ArtistName:  it.ArtistName,
			TrackName:   it.TrackName,
			ReleaseName: it.ReleaseName,
			DurationMs:  int32(it.Duration.Milliseconds()),
			ListenedAt:  it.ListenedAt,
		})
		if err != nil {
			return 0, fmt.Errorf("insert scrobble: %w", err)
		}
		inserted += int(n)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return inserted, nil
}

func (s *Store) RecentScrobbles(ctx context.Context, userID int64, limit int) ([]scrobble.Recent, error) {
	rows, err := s.q.ListRecentScrobbles(ctx, db.ListRecentScrobblesParams{
		UserID: userID,
		Limit:  int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]scrobble.Recent, 0, len(rows))
	for _, r := range rows {
		out = append(out, scrobble.Recent{
			ArtistName:  r.ArtistName,
			TrackName:   r.TrackName,
			ReleaseName: r.ReleaseName,
			ListenedAt:  r.ListenedAt,
		})
	}
	return out, nil
}

// CreateUserWithToken creates a user and their first API token in one transaction.
func (s *Store) CreateUserWithToken(ctx context.Context, username string, tokenHash []byte) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	q := s.q.WithTx(tx)
	id, err := q.CreateUser(ctx, username)
	if err != nil {
		return 0, fmt.Errorf("create user: %w", err)
	}
	if err := q.CreateAPIToken(ctx, db.CreateAPITokenParams{UserID: id, TokenHash: tokenHash}); err != nil {
		return 0, fmt.Errorf("create token: %w", err)
	}
	return id, tx.Commit(ctx)
}

// CreateAuthUser creates a browser-login account.
func (s *Store) CreateAuthUser(ctx context.Context, username, passwordHash string) (auth.User, error) {
	row, err := s.q.CreateAuthUser(ctx, db.CreateAuthUserParams{
		Username:     username,
		PasswordHash: passwordHash,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return auth.User{}, auth.ErrUsernameTaken
		}
		return auth.User{}, err
	}
	return auth.User{
		ID:           row.ID,
		Username:     row.Username,
		PasswordHash: row.PasswordHash,
		SessionEpoch: row.SessionEpoch,
	}, nil
}

// AuthUserByUsername returns a user and password hash for login verification.
func (s *Store) AuthUserByUsername(ctx context.Context, username string) (auth.User, error) {
	row, err := s.q.GetAuthUserByUsername(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.User{}, auth.ErrInvalidCredentials
	}
	if err != nil {
		return auth.User{}, err
	}
	return auth.User{
		ID:           row.ID,
		Username:     row.Username,
		PasswordHash: row.PasswordHash,
		SessionEpoch: row.SessionEpoch,
	}, nil
}

// AuthUserBySession verifies both the user ID and session_epoch stored in SCS.
func (s *Store) AuthUserBySession(ctx context.Context, userID, sessionEpoch int64) (auth.User, error) {
	row, err := s.q.GetAuthUserBySession(ctx, db.GetAuthUserBySessionParams{
		ID:           userID,
		SessionEpoch: sessionEpoch,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.User{}, auth.ErrNotAuthenticated
	}
	if err != nil {
		return auth.User{}, err
	}
	return auth.User{
		ID:           row.ID,
		Username:     row.Username,
		PasswordHash: row.PasswordHash,
		SessionEpoch: row.SessionEpoch,
	}, nil
}

// UserByUsername implements web.Store.
func (s *Store) UserByUsername(ctx context.Context, username string) (web.User, error) {
	u, err := s.q.GetUserByUsername(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return web.User{}, web.ErrNotFound
	}
	if err != nil {
		return web.User{}, err
	}
	return web.User{ID: u.ID, Username: u.Username}, nil
}

// ScrobblesPage implements web.Store: up to limit scrobbles, newest first, strictly
// older than the cursor (or from the very newest when before is nil).
func (s *Store) ScrobblesPage(ctx context.Context, userID int64, before *web.Cursor, limit int) ([]web.Scrobble, error) {
	var (
		rows []db.Scrobble
		err  error
	)
	if before == nil {
		rows, err = s.q.ListScrobblesPage(ctx, db.ListScrobblesPageParams{
			UserID:   userID,
			PageSize: int32(limit),
		})
	} else {
		rows, err = s.q.ListScrobblesPageBefore(ctx, db.ListScrobblesPageBeforeParams{
			UserID:   userID,
			BeforeAt: before.ListenedAt,
			BeforeID: before.ID,
			PageSize: int32(limit),
		})
	}
	if err != nil {
		return nil, err
	}
	out := make([]web.Scrobble, 0, len(rows))
	for _, r := range rows {
		out = append(out, web.Scrobble{
			ID:         r.ID,
			Artist:     r.ArtistName,
			Track:      r.TrackName,
			Release:    r.ReleaseName,
			ListenedAt: r.ListenedAt,
		})
	}
	return out, nil
}
