# M0 findings

**Date:** 2026-12-02. **Host:** Ubuntu 26.04.1 LTS (x86_64, 16 cores, 14 GiB), Docker 29.10, Incus 7.7 (Zabbly stable), Go 1.27.4.

M0's job was to retire the risky assumptions before writing much Go. Most held. One did not: **exec environment variables are visible through the Incus API** (see [Secrets in exec env](#secrets-in-exec-env)). That exposure is accepted and documented in ADR 0010.

Spike code and configs are in [`spikes/m0/`](../spikes/m0/).

## Summary

| Check | Result |
|---|---|
| Incus source | Zabbly stable, 7.7 (client and server). Matches the v7 Go client, so the v7-client/6.0-daemon risk is gone |
| v7 Go client: create, start, exec (env, PTY, window size), file push/pull, stop, delete | ✅ all work. VM create + start from a cached image: 3 s |
| Exec env visible via Incus | ⚠️ **yes**, in operation metadata and `incus monitor` events (not in on-disk logs or instance config). Accepted and documented in ADR 0010 |
| virtiofs hot add / hot remove / `readonly` toggle on a running VM | ✅ all live, no restart needed |
| Static IP via `ipv4.address` on the NIC | ✅ fixed DHCP lease on sandybr0 (also via `device set` on an existing NIC) |
| No DNS, no route from the guest | ✅ `getent` fails, direct `1.1.1.1` times out |
| smokescreen image | ✅ `ghcr.io/stripe/smokescreen:v1.0.1@sha256:e62052a184ce5ef97c32b00a32583fc5376d4ca5d9ec941cf9a4566eef0556e8` |
| smokescreen without client certs | ⚠️ needs `allow_missing_role: true` in the config file (as ADR 0006 assumed); otherwise every request is `407 Client role cannot be determined` |
| smokescreen denies CGNAT by default | ✅ `denied by rule 'Deny: CGNAT Range'` (keep the explicit `deny_ranges` entry anyway) |
| Hardened run: host network, uid 64128, read-only rootfs, `cap_drop ALL`, listen 10.88.0.1 only | ✅ |
| Ubuntu 26.04 `nodejs` ≥ 22 | ✅ 22.22.1 |
| Claude Code and pi install from `registry.npmjs.org` only, through the proxy | ✅ |
| Pinned harness versions | Claude Code 2.1.334 ✅. pi ✅ renamed to `@earendil-works/pi-coding-agent`, pinned at 1.7.0 |
| `cloud-init clean` + re-run on an image built from a local image | ✅ behaves like a first boot |
| Removing sudo | ⚠️ 26.04 ships **sudo-rs**: remove both `sudo` and `sudo-rs`. Then cloud-init, auditd and `incus-agent` are fine |
| v1 bash flow end to end | ⏭️ skipped: everything it would prove was exercised directly above |
| Hostname-ACL denials do no DNS lookup | ⚠️ smokescreen logs `dns_lookup_time_ms: 0` for denied hosts; the `tcpdump` confirmation needs root and is still to do |
| Claude Code with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`: no denied requests in a real session | ⏭️ needs an API key; still to do |

## Details

### Incus

- The CLI's `-n sandybr0 -d eth0,ipv4.address=…` works with `incus launch`. One `incus launch` that also passed `-c cloud-init.user-data="$(cat …)"` hung client-side with no server operation; `init` → `config set` → `start` worked. sandy uses the Go client anyway, but note it for manual testing.
- `incus publish` of a ~1.9 GiB VM took 69 s on a `dir` pool. Worth trying a `btrfs` or `zfs` pool before M3 (snapshots, layered builds).
- The `images:ubuntu/26.04/cloud` image has a default user at uid 1000 (`ubuntu`, primary group `lxd`). `sandy-base` must not create it (cloud-init `users:` without `default`), so `agent` can be uid 1000 as ADR 0012 says.
- `motd-news` tries `motd.ubuntu.com` and is denied by the proxy. Disable `motd-news.timer` in `sandy-base`.

### Secrets in exec env

`ExecInstance` with `Environment: {SANDY_TEST: <secret>}` puts the value in:

- the exec **operation's metadata** (`GET /1.0/operations/<id>`, and the operation returned to the caller), while the operation exists;
- **`incus monitor`** operation events (Pending, Running, Success): 10 of the 14 hits;
- **`incus monitor` debug log events** (the request body and the operation): the other 4, only if someone subscribes at debug level.

It is **not** in `incus info --show-log`, the instance config, or any host process's `/proc/*/cmdline`.

Who can see it: any client of the Incus API, i.e. members of `incus-admin` (root-equivalent) and anyone holding a trusted client certificate if the HTTPS listener is ever enabled. A one-shot `GET` loses the race unless it is timed, but `incus monitor` sees every exec.

This answers ADR 0010's open question with "yes". Options, for a decision:

1. **Accept and document it.** `incus-admin` is root-equivalent; anyone in it can already `incus exec` into the VM and read the agent's environment. Cheapest; ADR 0010's "never argv" goal still holds.
2. **Deliver secrets over stdin.** Exec a small guest wrapper (`sandy-exec`, baked into `sandy-base`) that reads one JSON line of env from stdin with echo off, sets it, then `exec`s the harness on the PTY. Stdin is websocket data, not operation metadata. Costs a guest binary, and care with PTY mode (`stty -echo` before reading).
3. **Bring proxy-side key injection (M4) forward**, so the key never enters the VM at all. Biggest change; also removes the "agent can exfiltrate the key" risk.

**Decision (2026-12-02): option 1.** Documented in ADR 0010, with 3 as the real fix in M4. Option 2 is worth revisiting only if non-root access to the Incus API is ever expected.

### smokescreen

- No `--allow-missing-role` CLI flag; it is YAML only (`allow_missing_role: true`), so the proxy is configured with `--config-file` and a separate ACL file. A working pair is in `spikes/m0/smokescreen/`.
- The image's default user is 65532; running as 64128 works with a read-only rootfs.
- Decision reasons are in the JSON log (`requested_host`, `allow`, `decision_reason`, `dns_lookup_time_ms`), which is enough for the per-VM log filter.
- The `Self Connection` rule denies every host interface address, including the LAN IP and 10.88.0.1, even in an `open` ACL.

### Harnesses

- `@mariozechner/pi-coding-agent` is **deprecated**: "please use @earendil-works/pi-coding-agent instead going forward". The new package has the same maintainers and is at **1.7.0** (the old one stopped at 0.73.1). **Tried 1.7.0:** it installs from `registry.npmjs.org` only (engines `node >=22.19.0`, satisfied by 22.22.1), `pi --version` and `--help` run as an unprivileged user, and startup makes no network calls. ADR 0013 and `examples/config/images/default.yaml` now pin `@earendil-works/pi-coding-agent@1.7.0`.
- Both `claude --version` and `pi --version` run as uid 1000 with no DNS. A real session (needs a key) is still to do.

## Still open

- `tcpdump -i any port 53` during a denied CONNECT (needs root).
- A real Claude Code and pi session through the proxy (needs a key).
