// Package store adapts the sqlc-generated queries (internal/db) to the interfaces the
// rest of the app uses. Run `sqlc generate` before building.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"fm/internal/db"
	"fm/internal/scrobble"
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
	return scrobble.User{ID: row.ID, Username: row.Username}, nil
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
