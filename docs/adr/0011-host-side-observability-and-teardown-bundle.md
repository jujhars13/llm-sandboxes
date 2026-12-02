# 0011. Host-side observability and teardown bundle

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

We need to know what the agent did: commands, network requests, file changes, terminal output. Anything stored only in the guest can be altered by a compromised guest, and v1 only pulls audit logs at teardown, so a crash or forced delete loses them.

## Decision

All capture happens on the host or is streamed to it as it happens:
- **Network:** smokescreen JSON logs, filtered per VM by its static IP (`inbound_remote_addr`).
- **Audit:** auditd in the guest (exec, connect, writes to `/etc` and `/home/agent`); a background root `incus exec … tail -F /var/log/audit/audit.log` streams it to a host file the agent can't touch. No in-guest shipping agent.
- **Terminal:** `shell` and `run` record asciicast v2 written directly by the CLI (header, `o` output events, `r` resize events; ~80 lines of Go, no asciinema dependency).
- **Bundle on `down`:** `manifest.json` (IP, image fingerprint, times, harness, allowlist hash, mounts), `proxy.jsonl`, `audit.txt`, `workdir.diff`, `*.cast`. **`down` refuses to delete the VM if collection fails** unless `--force`.

## Alternatives considered

- **Vector / Fluent Bit in the guest:** another component in a guest we don't trust; tail-over-exec needs nothing.
- **asciinema:** extra dependency for a simple format.
- **Tetragon / Falco:** richer eBPF events; deferred to M4.

## Consequences

- `ephemeral: true` is only safe once the live audit stream is proven (M3).
- The `local` log driver caps proxy logs at ~1 GB; per-VM archives are kept and can be pruned (e.g. 90 days).
- auditd is only trustworthy while the agent lacks guest root.
