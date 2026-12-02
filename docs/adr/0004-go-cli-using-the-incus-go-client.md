# 0004. Go CLI using the Incus Go client

- **Status:** Accepted (client/daemon compatibility to be validated in M0)
- **Date:** 2026-12-02

## Context

v1 is a bash wrapper around the `incus` CLI. Problems:
- It passes `--env OPENAI_API_KEY=…` in argv, readable by any local user via `/proc/*/cmdline`.
- `wait_ready` loops forever; errors are untyped.
- It's untestable, and hard to extend to per-sandbox config, multiple mounts, verification and recording.

## Decision

Rewrite as a single Go binary, `sandy`:
- **Incus Go client** (`github.com/lxc/incus/v7/client`) over the unix socket, not a shell-out. It covers create-from-alias with devices, interactive exec with uid/gid/env/cwd and PTY resize, file pull, publish, list, snapshots and hot device updates. `InstanceServer` is an interface, so tests use a fake.
- **kong** for CLI parsing (struct-based, one dependency, enough for ~12 commands).
- **gopkg.in/yaml.v3** with `KnownFields(true)`.
- **Docker** via `docker compose` with an embedded compose file (project `sandy`), not the Docker SDK.
- Assets (compose, smokescreen config, nft rules, cloud-init) embedded with `go:embed` and rendered from config.

## Alternatives considered

- **Keep bash:** see context.
- **Shell out to `incus` from Go:** keeps the argv leak and string-parsing.
- **Cobra:** more than we need.
- **Docker Go SDK:** `docker/docker` is frozen and `moby/moby/client` is still v0.x; not worth it for one container.

## Consequences

- Secrets travel over the Incus socket, not argv.
- Timeouts and typed errors everywhere.
- Risk: the v7 client against Ubuntu's incus 6.0.5 LTS daemon is untested. M0 spike; fallbacks are the Zabbly stable daemon or the v6 client.
