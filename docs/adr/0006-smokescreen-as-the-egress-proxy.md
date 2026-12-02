# 0006. smokescreen as the egress proxy

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

v1 uses squid. It works and hot-reloads, but starts as root, needs a custom logformat for JSON, and private-IP denial is a set of manual ACLs. Squid also resolves names it then denies, so the proxy itself can be a DNS exfiltration channel.

## Decision

Use **[smokescreen](https://github.com/stripe/smokescreen)** (Stripe):
- Purpose-built egress proxy; handles CONNECT and plain HTTP (needed for apt).
- **ACL checked before DNS resolution**, so denied names never generate a lookup.
- Denies private, self and NAT64 destinations by default; we also set explicit `deny_ranges` (RFC1918, CGNAT, link-local, loopback, ULA, IPv6 link-local).
- JSON logs including `inbound_remote_addr`; runs as non-root.
- Pinned public resolvers (`1.1.1.1`, `9.9.9.9`) so it can't resolve LAN or MagicDNS names.
- One `default` ACL (`allow_missing_role: true`). Note `*.x` does not match `x`; list both.

**Phase 2 (M4):** a small Go binary in this repo embedding the smokescreen library, setting the role from source IP → sandbox name. This gives per-VM ACLs (`allowlist_extra`), the VM name in every log line, and in-process ACL reload.

## Alternatives considered

| Option | Verdict |
|---|---|
| squid | Works, hot reload, but root start, manual JSON/private-IP config, resolves before deny |
| tinyproxy | Too weak |
| mitmproxy | Full request visibility, but needs a CA in the image and breaks pinned clients. Maybe later for specific domains |
| Envoy | Overkill |

## Consequences

- No hot reload: SIGHUP is graceful shutdown, so allowlist changes need `docker restart sandy-proxy` (~1s of dropped tunnels).
- No per-client identity without mTLS until phase 2; all VMs share one ACL.
- Image tag and digest to be pinned in M0. Pinned: `ghcr.io/stripe/smokescreen:v1.0.1@sha256:e62052a184ce5ef97c32b00a32583fc5376d4ca5d9ec941cf9a4566eef0556e8`. `allow_missing_role` is YAML only (no CLI flag), so the proxy runs with `--config-file`.
