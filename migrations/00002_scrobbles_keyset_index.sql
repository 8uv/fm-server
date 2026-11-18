-- +goose Up
-- Serves keyset pagination: WHERE user_id = ? AND (listened_at, id) < (?, ?)
-- ORDER BY listened_at DESC, id DESC. The id tiebreaker matters because two scrobbles
-- by one user can share a listened_at; without it a page boundary could skip or repeat rows.
CREATE INDEX scrobbles_user_listened_idx ON scrobbles (user_id, listened_at DESC, id DESC);

-- +goose Down
DROP INDEX scrobbles_user_listened_idx;
