export DATABASE_URL ?= postgres://crossripple:crossripple@127.0.0.1:5432/crossripple
export TEST_DATABASE_URL ?= $(DATABASE_URL)

build: ## the program in bin/
	go build -trimpath -o bin/crossripple ./cmd/crossripple

db: ## Postgres with pgvector on this computer
	docker compose up -d --wait db

test:
	go test ./...

race:
	go test -race ./...

fuzz:
	go test ./internal/source -run xxx -fuzz FuzzParse -fuzztime 1m

lint:
	golangci-lint run ./...

eval: ## measure on public projects, see docs/results.md
	go run ./eval -models "$(MODELS)"

.PHONY: build db test race fuzz lint eval
