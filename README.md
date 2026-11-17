## Installation

```sh

docker compose up -d
export DATABASE_URL='postgres://admin:admin@localhost:5432/fm?sslmode=disable'
goose -dir migrations postgres "$DATABASE_URL" up

go run ./cmd/createuser test_user
go run ./cmd/server
