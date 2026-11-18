## Installation

```sh

docker compose up -d
export DATABASE_URL='postgres://admin:admin@localhost:5432/fm?sslmode=disable'
goose -dir migrations postgres "$DATABASE_URL" up

go run ./cmd/createuser test_user
go run ./cmd/server
```

The web server provides browser account flows at `/signup` and `/login`. Sessions are
stored in PostgreSQL by SCS and expire after 30 days. Set `COOKIE_SECURE=true` when
serving the site over HTTPS; the default is `false` for local HTTP development.
