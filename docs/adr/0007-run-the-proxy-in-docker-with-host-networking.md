# 0007. Run the proxy in Docker with host networking

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

Docker is already on the host. Running smokescreen in a container gives a pinned binary, a read-only rootfs and dropped capabilities. The question is how the container's networking interacts with the `inet sandy` nft table ([ADR 0003](0003-default-deny-egress-through-a-host-proxy.md)).

## Decision

Run `sandy-proxy` via an embedded `compose.yaml` with **`network_mode: host`**, listening on `10.88.0.1:3128` only. Hardening: `user: 64128:64128`, `read_only`, `cap_drop: [ALL]`, `no-new-privileges`, pids and memory limits, image pinned by digest, `restart: always`, `local` log driver (50m × 20).

Because a host-netns proxy could reach the LAN, Tailscale or host services, add a second layer: an nft **output** chain that drops traffic from uid 64128 to private, CGNAT, link-local and ULA ranges and to `tailscale0`, except via `sandybr0`.

Enable `incus.service` (not just socket activation) so the bridge exists at boot; if it's missing, the proxy exits and `restart: always` retries.

## Alternatives considered

| Option | Why not |
|---|---|
| `-p 10.88.0.1:3128:3128` | DNAT sends traffic into FORWARD, where our table drops it. Fixing needs `ip_forward=1` and a carve-out; Docker's nftables backend is experimental in 29.x (no DOCKER-USER); docker-proxy fails if the bridge isn't up |
| macvlan/ipvlan on sandybr0 | Docker IPAM and Incus DHCP fight over the subnet; L2 traffic skips host INPUT rules |
| Host squid/smokescreen as a systemd service | Works; loses the pinned image and container hardening |

## Consequences

- Traffic hits INPUT, so the existing nft rules stay valid; source IP is preserved; Docker adds no rules.
- Only `docker restart` is used for config changes. `compose down` deletes container logs.
- Reading proxy logs needs the docker group (root-equivalent anyway). The v1 `proxy` group and the squid package go away.
- The image has no curl, so health checks are done from the host through the proxy (`up`, `doctor`).
