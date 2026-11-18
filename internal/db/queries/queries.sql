-- name: CreateUser :one
INSERT INTO users (username)
VALUES ($1)
RETURNING id;

-- name: CreateAuthUser :one
INSERT INTO users (username, password_hash)
VALUES ($1, $2)
RETURNING id, username, password_hash, session_epoch;

-- name: GetAuthUserByUsername :one
SELECT id, username, password_hash, session_epoch
FROM users
WHERE username = sqlc.arg(username);

-- name: GetAuthUserBySession :one
SELECT id, username, password_hash, session_epoch
FROM users
WHERE id = sqlc.arg(id)
  AND session_epoch = sqlc.arg(session_epoch);

-- name: CreateAPIToken :exec
INSERT INTO api_tokens (user_id, token_hash)
VALUES ($1, $2);

-- name: GetUserByTokenHash :one
SELECT u.id, u.username
FROM api_tokens t
JOIN users u ON u.id = t.user_id
WHERE t.token_hash = $1;

-- name: InsertScrobble :execrows
INSERT INTO scrobbles (user_id, artist_name, track_name, release_name, duration_ms, listened_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT ON CONSTRAINT scrobbles_dedupe DO NOTHING;

-- name: ListRecentScrobbles :many
SELECT artist_name, track_name, release_name, listened_at
FROM scrobbles
WHERE user_id = $1
ORDER BY listened_at DESC
LIMIT $2;

-- name: GetUserByUsername :one
SELECT id, username
FROM users
WHERE username = sqlc.arg(username);

-- name: ListScrobblesPage :many
-- First page of a user's history, newest first. Keyset pagination: later pages use
-- ListScrobblesPageBefore with the (listened_at, id) of the last row already shown.
-- Every scrobbles column is selected on purpose, so sqlc returns the shared Scrobble
-- model for both page queries and the Go side needs only one conversion loop.
SELECT id, user_id, artist_name, track_name, release_name, duration_ms, listened_at, created_at
FROM scrobbles
WHERE user_id = sqlc.arg(user_id)
ORDER BY listened_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- name: ListScrobblesPageBefore :many
-- The row comparison matches the (user_id, listened_at DESC, id DESC) index exactly, so
-- cost stays flat however deep the user pages. OFFSET would get slower with every page.
SELECT id, user_id, artist_name, track_name, release_name, duration_ms, listened_at, created_at
FROM scrobbles
WHERE user_id = sqlc.arg(user_id)
  AND (listened_at, id) < (sqlc.arg(before_at)::timestamptz, sqlc.arg(before_id)::bigint)
ORDER BY listened_at DESC, id DESC
LIMIT sqlc.arg(page_size);
