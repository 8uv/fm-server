package auth

import (
	"context"

	"github.com/alexedwards/argon2id"
)

var params = &argon2id.Params{
	Memory: 24 * 1024, Iterations: 2, Parallelism: 2, SaltLength: 16, KeyLength: 32,
}

type Hasher struct {
	sem   chan struct{}
	dummy string
}

func NewHasher(maxConcurrent int) (*Hasher, error) {
	dummy, err := argon2id.CreateHash("asdjsadjasdlkj", params)
	if err != nil {
		return nil, err
	}
	return &Hasher{sem: make(chan struct{}, maxConcurrent), dummy: dummy}, nil
}

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}: // wait until space is free
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) Hash(ctx context.Context, pw string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer func() { <-h.sem }()
	return argon2id.CreateHash(pw, params)
}

func (h *Hasher) Verify(ctx context.Context, pw, hash string) (bool, error) {
	known := hash != ""
	if !known {
		hash = h.dummy
	}
	if err := h.acquire(ctx); err != nil {
		return false, err
	}
	defer func() { <-h.sem }()
	ok, err := argon2id.ComparePasswordAndHash(pw, hash)
	return ok && known, err
}
