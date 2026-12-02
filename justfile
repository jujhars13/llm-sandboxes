# sandy: run `just` to list recipes.

bin := "bin/sandy"
pkg := "github.com/jujhars13/llm-sandboxes/internal/version"
version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
commit := `git rev-parse --short HEAD 2>/dev/null || echo none`
date := `date -u +%Y-%m-%dT%H:%M:%SZ`
ldflags := "-s -w -X " + pkg + ".Version=" + version + " -X " + pkg + ".Commit=" + commit + " -X " + pkg + ".Date=" + date

default:
    @just --list

# Build ./bin/sandy
build:
    CGO_ENABLED=0 go build -trimpath -ldflags '{{ldflags}}' -o {{bin}} ./cmd/sandy

# Unit tests
test:
    go test -race ./...

# Integration tests: needs KVM, Incus and Docker on this machine
test-integration:
    go test -race -tags integration -count=1 ./...

# Lint with golangci-lint
lint:
    golangci-lint run

# Format code
fmt:
    golangci-lint fmt

# Tidy go.mod and check nothing changed
tidy:
    go mod tidy
    git diff --exit-code go.mod go.sum

# Everything CI runs
ci: tidy lint test build

# Install sandy to ~/.local/bin
install: build
    install -Dm755 {{bin}} ~/.local/bin/sandy

# Local release dry run (binaries in ./dist)
snapshot:
    goreleaser release --snapshot --clean

clean:
    rm -rf bin dist
