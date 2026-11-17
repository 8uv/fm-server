-- +goose Up
CREATE TABLE users (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username   TEXT        NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Only a SHA-256 hash of each token is stored, never the token itself.
CREATE TABLE api_tokens (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash BYTEA       NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Phase 1 stores the raw strings the scrobbler sent. Phase 4 adds MusicBrainz IDs.
CREATE TABLE scrobbles (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    artist_name  TEXT        NOT NULL,
    track_name   TEXT        NOT NULL,
    release_name TEXT        NOT NULL DEFAULT '',
    duration_ms  INTEGER     NOT NULL DEFAULT 0,
    listened_at  TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- Dedupe rule: the same user can't have the same track at the same instant twice.
    -- This also creates an index on (user_id, listened_at, ...), which serves
    -- "recent scrobbles for a user" queries. Including listened_at here keeps the
    -- door open for partitioning the table by month later.
    CONSTRAINT scrobbles_dedupe UNIQUE (user_id, listened_at, artist_name, track_name)
);

-- +goose Down
DROP TABLE scrobbles;
DROP TABLE api_tokens;
DROP TABLE users;
