# List available recipes.
default:
    @just --list

# Format and vet the whole module.
lint:
    gofmt -l .
    go vet ./...

# Run unit and integration tests (real Postgres/git, no mocks; requires Docker).
test:
    go test ./... -race

# Run the full end-to-end suite: runs the real agent binary against local fixtures.
test-e2e:
    go test -tags=e2e ./test/e2e/... -v -timeout 5m

# Run everything: lint, unit/integration tests, and the e2e suite.
check: lint test test-e2e

# Build the agent binary for the current platform into bin/.
build:
    go build -o bin/homestead-agent ./cmd/agent
