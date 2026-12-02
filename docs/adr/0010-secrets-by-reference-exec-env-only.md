# 0010. Secrets by reference, exec env only

- **Status:** Accepted (M0: Incus does expose exec env in operation metadata and events; mitigation to be decided, see [M0 findings](../m0-findings.md#secrets-in-exec-env)). Extended to all variables by [ADR 0014](0014-environment-injection-per-exec.md)
- **Date:** 2026-12-02

## Context

Harnesses need API keys. v1 passes them in `incus exec --env` argv, visible to any local user via `/proc/*/cmdline`. Keys written to cloud-init, `user.*` config or files in the image persist and can be read later or end up in published images.

## Decision

- Config refers to secrets **by name only** (`harnesses.codex.secrets: [OPENAI_API_KEY]`).
- Values come from the OS keyring or a file that must be mode 0600 (refused otherwise).
- Values go **only** into the `Environment` of the exec request sent over the Incus socket. Never argv, `user.*` config, cloud-init or files in the guest.

## Consequences

- No exposure via host process listings; `verify` checks `/proc/*/cmdline` during a session.
- The key is still in the VM's process environment, so the agent can read and exfiltrate it via an allowlisted domain. M4 moves the key to the proxy (injected on the way out, TLS interception for those hosts only).
- Open: whether `incus monitor` or operation metadata echoes exec env. If yes, document it and prioritise proxy-side injection.
  - **M0 answer (2026-12-02): yes.** The value is in the exec operation's metadata and in `incus monitor` operation and debug-log events, visible to any Incus API client (`incus-admin`, root-equivalent). It is not in on-disk logs, the instance config or host `/proc/*/cmdline`. Options are in the [M0 findings](../m0-findings.md#secrets-in-exec-env).
