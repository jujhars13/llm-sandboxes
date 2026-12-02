# 0008. virtiofs for shares, not NFS

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

Sandboxes need host directories (code, datasets) inside the VM. An NFS server in Docker was considered so shares could be managed independently of Incus.

## Decision

Use **Incus disk devices over virtiofs**, with `io.bus: virtiofs` set explicitly. Mounts are added at create time; hot add/remove/readonly changes go through `UpdateInstance` where supported. Default mode is `clone` for git repos ([ADR 0009](0009-clone-mode-for-git-mounts.md)) and `ro` for data.

## Alternatives considered

**NFS server in Docker: rejected.**
- Opens a new port to the guest, widening the [ADR 0003](0003-default-deny-egress-through-a-host-proxy.md) surface.
- AUTH_SYS trusts client-claimed uids.
- Kernel nfsd needs a privileged container anyway.

**9p:** Incus may silently fall back to it on `io.bus: auto`; it can't be hotplugged and is slower.

## Consequences

- The guest agent uid (1000) matches the host user, so files come back owned correctly.
- Hot remove and read-only toggling on a running VM aren't documented. M0 tests them; fallback is stop → edit → start.
- `doctor` checks `virtiofsd` is present.
