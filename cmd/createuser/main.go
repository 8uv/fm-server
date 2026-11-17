// createuser makes a user and prints their API token once. Only the token's hash is
// stored, so if you lose it you'll need to create a new one.
//
//	go run ./cmd/createuser alice
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"fm/internal/scrobble"
	"fm/internal/store"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: createuser <username>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(username string) error {
	ctx := context.Background()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://admin:admin@localhost:5432/fm?sslmode=disable"
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := hex.EncodeToString(raw)

	id, err := store.New(pool).CreateUserWithToken(ctx, username, scrobble.HashToken(token))
	if err != nil {
		return err
	}
	fmt.Printf("created user %q (id %d)\nAPI token (shown once): %s\n", username, id, token)
	return nil
}
