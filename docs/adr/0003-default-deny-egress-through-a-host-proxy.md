# 0003. Default-deny egress through a host proxy

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

The original idea was a deny list of domains and IPs. An agent blocked on one domain will try a mirror, a raw IP, DNS-over-HTTPS, a pastebin or DNS tunnelling. Any control enforced inside the guest can be disabled by whoever gets root there.

## Decision

- **Allowlist, not deny list.** The VM has no route out: the bridge `sandybr0` (10.88.0.1/24) has NAT and IPv6 off.
- **Enforce on the host** with our own nftables table `inet sandy`: from `sandybr0` only DHCP (udp/67) and the proxy (tcp/3128 on 10.88.0.1) are accepted; everything else in input and forward is counted and dropped. No DNS is offered to the guest.
- **All egress goes through an HTTP(S) proxy** with a domain allowlist; its logs are the network audit trail.
- The table is loaded from `/etc/sandy/sandy.nft` by a oneshot systemd unit, created-then-deleted so reloads are idempotent, and never via `/etc/nftables.conf` (which flushes Docker's and Incus's rules).

## Alternatives considered

- **Incus network ACLs only:** don't cover traffic to the host itself (other ports, DNS on the bridge).
- **In-guest firewall:** defeated by guest root.

## Consequences

- No DNS tunnelling, raw-IP or DoH bypass, because there is nothing to route to.
- Allowlisted domains remain exfiltration channels (GitHub especially). Keep the list short.
- SSH git remotes don't work; HTTPS through the proxy only.
- Our `drop` wins regardless of other tables, but another table's earlier drop can still break DHCP; `doctor` should check.
