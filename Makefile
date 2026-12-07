# Developer shortcuts. Every target is a plain Go command, so Windows users can run the
# commands directly (see README "Testing").
TEMPL       := go run github.com/a-h/templ/cmd/templ@v0.3.1118
STATICCHECK := go run honnef.co/go/tools/cmd/staticcheck@v0.8.2

.PHONY: run generate fmt lint test race eval check docker

run:            ## start the app (needs `docker compose up -d db`)
	go run ./cmd/server

generate:       ## regenerate Templ components
	$(TEMPL) generate -path internal/web/views

fmt:
	gofmt -w .

lint:           ## vet + staticcheck
	go vet ./...
	$(STATICCHECK) ./...

test:           ## full suite; fails (instead of skipping) when PostgreSQL is down
	REQUIRE_DB=1 go test ./...

race:
	REQUIRE_DB=1 go test -race ./...

eval:           ## agent evaluation scorecard (no API key needed)
	go run ./cmd/agenteval -md docs/AGENT_EVAL.md

check: generate lint test eval  ## what CI runs

docker:
	docker compose --profile app up -d --build
