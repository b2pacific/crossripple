export DATABASE_URL ?= postgres://coderag:coderag@127.0.0.1:5432/coderag
export TEST_DATABASE_URL ?= $(DATABASE_URL)

build: ## the program in bin/
	go build -trimpath -o bin/code-rag ./cmd/code-rag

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
