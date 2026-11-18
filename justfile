set shell := ["bash", "-euc"]

default:
    @just --list

# One-time setup. Tools are pinned in go.mod (the `tool` directive), so the templ CLI
# and the templ library are always the same version.
setup:
    go get -tool github.com/a-h/templ/cmd/templ@latest
    go get github.com/jackc/pgx/v5@latest
    just generate
    go mod tidy

# Regenerate code from SQL (sqlc) and templates (templ).
generate:
    sqlc generate
    go tool templ generate

# Build the Tailwind stylesheet. Needs the standalone Tailwind CLI v4 on your PATH
# (https://github.com/tailwindlabs/tailwindcss/releases). It scans the .templ files for classes.
css:
    tailwindcss -i internal/web/css/input.css -o internal/web/static/app.css --minify

css-watch:
    tailwindcss -i internal/web/css/input.css -o internal/web/static/app.css --watch

# Rebuild and restart the server on every change (needs `air`).
# Run `just css-watch` in a second terminal while editing templates.
dev:
    air

run:
    go run ./cmd/server

test:
    go test -race ./...
