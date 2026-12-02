# 0015. The git tag is the version

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

`sandy version` must say exactly which release a binary is, and released binaries are what the teardown bundle and bug reports will point at. Version numbers kept in source files (a `VERSION` file, a constant, a changelog header) drift from the tags unless every release remembers to update them.

## Decision

- **The annotated git tag `vMAJOR.MINOR.PATCH[-pre]` is the only place a version lives.** Nothing in the source tree holds a version number; `internal/version.Version` defaults to `dev`.
- **Builds stamp the version in at link time,** in one format without the leading `v`:
  - Release builds: goreleaser's `{{.Version}}` from the tag (`0.2.0`, `0.3.0-rc.1`).
  - Local builds (`just build`): `git describe --tags --always --dirty` with the `v` stripped (`0.2.0-3-g60ac9f3-dirty`).
- **Tags are created by `just release <version>`,** which refuses unless:
  - the version is strict semver (no build metadata)
  - `HEAD` is `main`, the tree is clean, and `main` matches `origin/main`
  - the tag doesn't exist and is newer than the latest release tag (pre-releases sort before their release, so `v0.2.0-rc.2` after `v0.2.0` is refused)
  - for v2 and above, `go.mod`'s module path already ends in `/vN`
  - `just ci` passes

  It then creates an annotated tag and pushes only that tag.
- **The Release workflow checks again before publishing:** the tag is semver and its commit is on `main`, tests pass, and a test build's `sandy version` matches the tag. Only then does goreleaser publish.
- **A GitHub tag ruleset protects `v*`:** only the maintainer can create tags; nobody can update or delete them. Published versions never move.
- **Stay on v0** until the config format and CLI settle. Minor bumps may break things in v0 (semver allows it); patch bumps don't.

## Alternatives considered

| Option | Why not (for now) |
|---|---|
| `VERSION` file or constant, bumped by hand | Drifts from tags; two sources of truth |
| release-please / semantic-release (versions from conventional commits) | Needs conventional commit messages or PR titles everywhere; tags made with the default `GITHUB_TOKEN` don't trigger the release workflow (needs an App token or goreleaser in the same job); duplicate changelogs. Worth revisiting if releases become frequent |
| Plain `git tag && git push --tags` | No checks; easy to tag a dirty or unpushed tree, or push stray tags |

## Consequences

- A binary's version always matches a tag on `main`, or it says it's a dev build (`dev`, or a `git describe` string).
- Choosing the next version stays a deliberate human step.
- Going to v2 requires changing the module path to `github.com/jujhars13/llm-sandboxes/v2` and every internal import first. `just release` refuses until that's done.
- The Release workflow builds twice (a check build, then the release). It costs seconds.
- Pre-release ordering between two release candidates (`rc.1` vs `rc.2`) isn't checked.
