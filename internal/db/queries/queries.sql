-- name: CreateUser :one
INSERT INTO users (username)
VALUES ($1)
RETURNING id;

-- name: CreateAPIToken :exec
INSERT INTO api_tokens (user_id, token_hash)
VALUES ($1, $2);

-- name: GetUserIDByTokenHash :one
SELECT user_id
FROM api_tokens
WHERE token_hash = $1;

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
