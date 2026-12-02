# sandy: run `just` to list recipes.

bin := "bin/sandy"
pkg := "github.com/jujhars13/llm-sandboxes/internal/version"
# Same format as goreleaser's {{.Version}}: no leading v (e.g. 0.2.0, or 0.2.0-3-gabc1234-dirty)
version := `git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' | grep . || echo dev`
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

# Tag and push a release from an up-to-date, clean main: just release 0.2.0
release ver:
    #!/usr/bin/env bash
    set -euo pipefail
    die() { echo "release: $*" >&2; exit 1; }
    ver="{{ver}}"
    ver="${ver#v}"
    tag="v$ver"

    # Strict semver: MAJOR.MINOR.PATCH with optional -prerelease (no build metadata)
    semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$'
    [[ "$ver" =~ $semver ]] || die "'$ver' is not semver (MAJOR.MINOR.PATCH[-pre])"
    major="${BASH_REMATCH[1]}"

    # Go modules: v2+ needs a /vN module path, or `go install ...@vN` breaks
    if (( major >= 2 )); then
        grep -qE "^module .*/v${major}\$" go.mod || die "v${major} needs 'module .../v${major}' in go.mod first"
    fi

    [[ "$(git branch --show-current)" == main ]] || die "not on main"
    [[ -z "$(git status --porcelain)" ]] || die "working tree is not clean"
    git fetch --quiet --tags origin main
    [[ "$(git rev-parse HEAD)" == "$(git rev-parse origin/main)" ]] || die "main is not in sync with origin/main"
    ! git rev-parse --quiet --verify "refs/tags/$tag" >/dev/null || die "$tag already exists"

    # Must be newer than the latest release tag. Compares MAJOR.MINOR.PATCH; equal
    # cores are only allowed when moving on from a pre-release (rc.1 -> rc.2 -> final).
    latest="$(git -c versionsort.suffix=- tag --list 'v*' --sort=-v:refname | head -n1)"
    if [[ -n "$latest" ]]; then
        core="${ver%%-*}"; lcore="${latest#v}"; lcore="${lcore%%-*}"
        if [[ "$core" == "$lcore" ]]; then
            [[ "$latest" == *-* ]] || die "$tag is not newer than $latest"
        else
            [[ "$(printf '%s\n%s\n' "$lcore" "$core" | sort -V | tail -n1)" == "$core" ]] || die "$tag is older than $latest"
        fi
    fi

    just ci
    git tag --annotate "$tag" --message "sandy $tag"
    git push origin "refs/tags/$tag"
    echo "pushed $tag: the Release workflow builds and publishes it"
