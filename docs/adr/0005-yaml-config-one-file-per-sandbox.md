# 0005. YAML config, one file per sandbox

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

v1 takes positional args (`up <name> <dir> [ro]`) and hard-codes sizes, allowlist and harness. We want several long-lived sandboxes with different mounts, sizes and harnesses, reproducible from a file.

## Decision

- **Global** `~/.config/sandy/config.yaml`: network, images, allowlist, named sizes, harnesses (command + required secret names), secret sources.
- **Per sandbox** `~/.config/sandy/sandboxes/<name>.yaml`: image, size, static IP, harness, mounts (`clone | rw | ro`), `allowlist_extra`, `snapshot_before_run`, `ephemeral`. `sandy up <name>` reads it.
- Strict decoding (unknown keys are errors) and validation (IP in CIDR and unique, mount sources exist, sizes resolve).
- **Never read a sandbox definition or allowlist from inside any mount source.** The CLI refuses such paths.
- Static IP per sandbox so proxy log lines map to exactly one VM.

## Consequences

- An agent can't widen its own allowlist or mounts for the next run by editing files it can see.
- `allowlist_extra` has no effect until per-VM proxy ACLs exist (M4, [ADR 0006](0006-smokescreen-as-the-egress-proxy.md)); validation should warn until then.
- IP allocation is manual; collisions are caught by validation.
