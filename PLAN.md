# Plan

Delivery plan for `llm-sandboxes` (v2 of the hand-rolled Incus + squid + bash setup). Decisions are recorded in [docs/adr/](docs/adr/); this file tracks what gets built, in what order, and how we know it works.

**Status (2026-12-05):** M0 spikes run ([findings](docs/m0-findings.md)); two checks open (both need root or an API key). M1: scaffolding, config, env, `incusx`, secrets and the `up`/`shell`/`run`/`down`/`ls` commands done; proxy (assets, lifecycle, `setup` rendering) done and tested against a real VM; `build` (base + `from:` layers, hardening-checked) done and built for real; `logs` done; Actions pinned; `up` timing explained (dir pool). Left: the root nft check, then the v1 checklist by hand.

## What changes from v1

| v1 (bash) | v2 |
|---|---|
| `~/bin/sandbox` bash wrapper shelling out to `incus` | Go CLI using the Incus Go client ([ADR 0004](docs/adr/0004-go-cli-using-the-incus-go-client.md)) |
| Positional args (`up <name> <dir> [ro]`) | Global config + one YAML per sandbox ([ADR 0005](docs/adr/0005-yaml-config-one-file-per-sandbox.md)) |
| squid on the host | smokescreen in Docker, host networking ([ADR 0006](docs/adr/0006-smokescreen-as-the-egress-proxy.md), [ADR 0007](docs/adr/0007-run-the-proxy-in-docker-with-host-networking.md)) |
| API key passed with `--env` in argv (visible in `/proc/*/cmdline`) | Secrets by name, sent over the socket into exec env only ([ADR 0010](docs/adr/0010-secrets-by-reference-exec-env-only.md)) |
| `git diff` run on the agent-writable repo on the host | `mode: clone` + hardened host git ([ADR 0009](docs/adr/0009-clone-mode-for-git-mounts.md)) |
| One `sbx-golden` image, unpinned, overwritten on rebuild | Layered images (`sandy-base` → `sandy-default` with Claude Code + pi → optional Codex / toolchains), pinned versions, dated aliases for rollback ([ADR 0012](docs/adr/0012-golden-images-layered-versioned-cloud-init-built.md)) |
| auditd pulled at teardown | Audit log streamed live to the host ([ADR 0011](docs/adr/0011-host-side-observability-and-teardown-bundle.md)) |
| `wait_ready` loops forever | Typed errors and timeouts |
| Manual checklist | `sandy verify` runs it automatically |

Dropped: NFS shares ([ADR 0008](docs/adr/0008-virtiofs-for-shares-not-nfs.md)).

## Milestones

### M0: prove the base

Goal: retire the risky assumptions before writing much Go.

- [x] Install Go and Incus (Docker 29.10 already present). Decided: Zabbly stable (Incus 7.7).
- [x] ~~Run the v1 bash flow by hand end to end~~: skipped, each piece was exercised directly by the spikes below.
- [x] Spike: v7 Incus Go client (`github.com/lxc/incus/v7/client`) against the installed daemon: create, exec with env + PTY, file pull, delete.
- [x] Spike: virtiofs with `io.bus: virtiofs` set explicitly. Hot-add a share to a running VM, hot-remove it, toggle `readonly`. Record which need stop/edit/start. **None do.**
- [x] Check whether `incus monitor`, operation metadata or incus-agent logs echo exec environment variables (ADR 0010, 0014). **They do**; accepted and documented in ADR 0010.
- [x] Pick and pin the smokescreen image tag and digest (`v1.0.1@sha256:e62052a1…0556e8`).
- [x] Check Ubuntu 26.04's `nodejs` is ≥ 22 (Claude Code's minimum): 22.22.1.
- [ ] Check Claude Code and pi install from `registry.npmjs.org` only, work through `HTTPS_PROXY` with no guest DNS, and Claude Code with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` leaves no denied requests in a normal session. Install and no-DNS parts done; a real session (needs a key) and a `tcpdump` of host DNS are still to do.
- [x] Pin Claude Code and pi versions: Claude Code 2.1.334; pi renamed upstream to `@earendil-works/pi-coding-agent`, pinned at 1.7.0.
- [x] Spike: on an image built `from` another local image, `cloud-init clean` + re-run behaves like a first boot.
- [x] Spike: `ipv4.address` on the NIC gives the VM a fixed DHCP address on sandybr0.
- [x] Check that removing the `sudo` package doesn't break cloud-init, auditd or `incus-agent`. It doesn't; 26.04 also needs `sudo-rs` removed.
- [x] Confirm whether smokescreen denies CGNAT (100.64.0.0/10) by default: it does.

Exit: a short M0 findings note in `docs/` and any ADRs updated or superseded.

### M1: parity with v1

- [x] `go mod init`, kong wiring, `cmd/sandy` (stub commands).
- [x] `justfile` with `build`, `test`, `test-integration`, `lint` (golangci-lint), `fmt` and `install` recipes. CI and docs call `just` recipes rather than raw `go` commands.
- [x] GitHub Actions: CI (tidy check, golangci-lint, `just test`, goreleaser snapshot build) and tag-triggered release (linux amd64/arm64 tarballs, checksums, SBOM, build provenance attestation). Dependabot for Go modules and actions.
- [x] Pin GitHub Actions to commit SHAs (with `# vX.Y.Z` comments, so Dependabot keeps updating them).
- [x] Versioning: tag is the version, `just release`, release workflow checks (ADR 0015).
- [ ] Add the `v*` tag ruleset in GitHub settings (steps in README → Releasing).
- [x] Sample configs in `examples/` parse and validate in a unit test (`internal/config`).
- [x] `internal/incusx`: thin wrapper over `InstanceServer` with timeouts, typed errors (`ErrNotFound`, `ErrExists`, `ErrNotReady`) and exit codes; `incusx/fake` for tests. Integration test (create → ready → exec → files → hot-add virtiofs → list → delete) passes on the real daemon. VMs name the NIC themselves (`enp5s0`), so IPs are found by eth0's MAC.
- [x] Why `up` is slow (measured 2026-12-05 on `sandy-it-default`, 1.6 GiB): **create 37 s** (the image is copied into a new volume because the `default` pool is `dir`, with no copy-on-write) and **start → agent 22 s** (firmware/OVMF with Secure Boot ~16 s before the kernel, guest boot 6 s, agent up at 4.7 s). Not virtiofs (same without mounts), not GRUB (timeout 0). The old ~2 min was the M0 test image.
- [ ] Use a `btrfs` or `zfs` storage pool for sandy (create becomes a clone, ~1 s; also needed for snapshots in M3). `doctor` should warn on a `dir` pool. Optional: shorten the 2 s agent poll.
- [ ] Set the guest hostname to the sandbox name on `up` (cloud-init is disabled, so it stays `distrobuilder-…`).
- [x] Commands `up`, `shell`, `run`, `down`, `ls` (`internal/sandbox`). Instances sandy didn't create are never changed or deleted. `down` collects the guest audit log and refuses to delete if that fails (`--force` overrides); the full bundle is M2. Integration test: up → run → shell (rw mount both ways) → down on the real daemon.
- [x] `ls`, `shell` and `down` work from Incus alone when the default config doesn't exist (or has no file for that sandbox). `shell` then gets the base and proxy env only (the proxy address is stored on the instance as `user.sandy.proxy`), no sandbox env or secrets. `up`, `run` and `build` still need the config; an explicit `--config` must exist.
- [x] Command `logs`: `sandy logs <name>` shows that sandbox's proxy decisions (picked from the shared smokescreen log by source IP; `-f`, `--since`, `--json`), `--audit` the guest audit log (`ausearch`, raw `tail -F` with `-f`). Works without the config.
- [x] Audit collection fixed: over exec, `ausearch` read stdin instead of the logs and returned nothing, so `down` had been saving empty `audit.txt` files. Now `--input-logs`, and `down` refuses (without `--force`) if the audit log comes back empty. Images are published with the build's audit log, journal and cloud-init logs cleared.
- [x] Interactive exec: raw mode, PTY, `window-resize` on the control websocket (`internal/term`). Not yet tried by hand in a real terminal.
- [x] Secrets from a 0600 file or the keyring (`secret-tool`, `service/account`) into exec `Environment` only (`internal/secrets`).
- [x] `assets/`: embedded `compose.yaml`, smokescreen `config.yaml` and `acl.yaml`, `sandy.nft` (with the proxy-uid output chain) and `sandy-nft.service`, rendered from `config.yaml` with golden-file tests. Bridge names are validated as interface names, since they go into the nft table.
- [x] `sandy.nft` loaded with `sandy-nft.service` (2026-12-05). From a sandbox, every host port except 3128 (including real listeners: rpcbind, Dropbox) is silently dropped.
- [ ] Reinstall `sandy.nft` with the fix: the output chain dropped the proxy's replies to the host's own connections (they loop back over lo to 10.88.0.1, inside 10/8), so `sandy proxy up`'s health check timed out. Now `ct state established,related` replies are accepted before the drops.
- [x] `build <image>` (`Manager.Build`): build VM on `build_ip`, `cloud-init status --wait` (fails on error or degraded; status and logs saved under `~/.local/state/sandy/builds/<image>/<ts>/`), disable cloud-init, reset machine-id, publish as `<image>/<YYYYMMDD-HHMM>` with `sandy.*` properties (parent fingerprint, cloud-init hash), move the plain alias. `from:` layers work if the parent is already built (re-armed with a drop-in so cloud-init can't create the default `ubuntu` user). Every layer must pass a hardening check (no `ubuntu` user, sudo, sudo-rs or sshd; agent uid 1000 and unprivileged; root locked) before it is published. Build VMs use the smallest configured disk, since an image's root size is a floor for every sandbox made from it. `--keep-failed` keeps the VM to debug. Built and checked on the dev host: base + default layers, then a sandbox from them.
- [x] `base.yaml` (hardening from ADR 0012) and `default.yaml` (Claude Code + pi, pinned, ADR 0013), in `examples/config/images/`. Fixed from real builds: integer `uid`, `SUDO_FORCE_REMOVE=yes` for the purge, hardening in one `sh -e` step (cloud-init only reports a failing *last* runcmd), `motd-news` off. Embedding them for a `sandy init` is a later convenience.
- [x] `internal/env`: build the exec environment in the ADR 0014 layers (base, proxy, harness, sandbox, secrets), reject reserved and secret-looking names, root execs get the base layer only. Golden-file tests for the merged map.
- [x] Harness `env` (non-secret) applied on exec; `sandy run <name> [harness] [-- args]` picks any configured harness.
- [x] Proxy lifecycle via `docker compose -p sandy` (`internal/proxy`): `sandy proxy up|status|restart`, and `sandy up` starts it first. Rendered files live in `~/.local/state/sandy/proxy`; an ACL change restarts the container (no reload in smokescreen). Mounts may not contain the state dir. Integration test: a real VM reaches an allowlisted host through the proxy; other hosts, the metadata IP and direct egress fail.
- [x] `sandy setup` renders the nft table and unit into `~/.local/state/sandy/host` and prints the root commands to install them (doing them itself is M2).
- [x] Unit tests: rendered assets as golden files, command logic against the fake.

Exit: `sandy up` → `run` → `down` works with smokescreen replacing squid; checklist items from v1 section 7 pass by hand.

### M2: config and safety

- [x] Global + per-sandbox YAML, strict decoding, validation (IP inside CIDR and unique, mounts exist, no config inside a mount source). Done early, in M1; not yet checked: that a sandbox's harness is installed in its image (images don't declare their harnesses yet).
- [ ] Static IP per sandbox via `ipv4.address` on the NIC (not cloud-init).
- [ ] Multiple mounts with `rw` / `ro` modes.
- [ ] `doctor` (read-only checks) and `setup` (idempotent root steps).
- [ ] `verify`: the full checklist below, run inside a real VM.
- [ ] asciicast v2 writer for `shell` and `run`.
- [ ] Live audit stream (root `incus exec … tail -F /var/log/audit/audit.log` → host file).
- [ ] Teardown bundle with `manifest.json` (env names and non-secret values, secret names only); `down` refuses to delete if collection fails unless `--force`.
- [ ] Hardened host git for `rw` mounts.

Exit: `sandy verify` passes on a fresh host after `setup`.

### M3: ergonomics

- [ ] `mode: clone` (clone into `~/.local/state/sandy/wt/<name>`, branch `sandy/<name>`, fetch back on `down`, explicit prune).
- [ ] `mount add|rm|ro|rw` subcommands (hot where M0 showed it works).
- [ ] `snapshot` / `reset`, `snapshot_before_run`.
- [ ] `ephemeral: true` (only once the audit stream is proven).
- [ ] Optional `sandy-codex` layer.
- [ ] Layered images: `from:`, rebuild stale parents first, Incus properties for parent fingerprint and cloud-init hash.
- [ ] Keep the last N builds, `build --prune`, `doctor` warns past `images_max_age`.
- [ ] Reserved build IP and build allowlist entries.
- [ ] Debian 13 (`images:debian/13/cloud`) as a second base.

### M4: deeper control

- [ ] Custom proxy binary in this repo embedding the smokescreen library: role from source IP → sandbox name, per-VM ACLs, `allowlist_extra`, in-process ACL reload, VM name in every log line. Multi-stage Dockerfile.
- [ ] Inject API keys at the proxy so they never enter the VM (TLS interception for those hosts only).
- [ ] Move build-time mirrors to a `build` proxy role so running sandboxes don't get them.
- [ ] Tetragon in `sandy-base`.

## Verification checklist

Everything here becomes a `sandy verify` check by M2.

Network (from inside the VM):
- [x] An allowlisted host (`https://api.openai.com`) works through the proxy.
- [x] `https://example.com` is denied by the proxy.
- [x] `curl --noproxy '*' -m5 https://1.1.1.1` times out (no route).
- [x] `getent hosts example.com` and `dig @10.88.0.1 example.com` fail (no DNS). (`dig` isn't in the image; udp/53 to the host is dropped by the input chain.)
- [x] Via the proxy: the host LAN IP, a Tailscale 100.x IP, `169.254.169.254` and `10.88.0.1:8080` are all denied.
- [x] A public name resolving to a private IP is denied (`localtest.me` allowlisted for the test → 127.0.0.1/::1, denied as a self connection).
- [ ] `CONNECT nonexistent-<random>.example.org` produces **no** DNS query on the host (`tcpdump -i any port 53`).
- [ ] `nft list table inet sandy` drop counters increase, including the output chain after the pivot tests.

Proxy container (host):
- [x] `docker inspect -f '{{.HostConfig.NetworkMode}} {{.Config.User}} {{.HostConfig.ReadonlyRootfs}}' sandy-proxy` → `host 64128:64128 true`.
- [x] `ss -ltnp | grep 3128` shows 10.88.0.1 only.

Guest:
- [x] `id` shows uid 1000 only; `sudo -l` is refused (sudo isn't installed).
- [x] `touch /work/x` appears on the host owned by the user (or fails on `ro`).

Lifecycle:
- [ ] After a host reboot the proxy comes up once sandybr0 exists.
- [ ] Allowlist change + `docker restart sandy-proxy` takes effect, and a running harness session recovers.
- [ ] `down` produces a non-empty bundle; `proxy.jsonl` contains only that VM's IP.

Secrets and host git:
- [x] The API key is absent from `ps -ef` / `/proc/*/cmdline` on the host during a session (canary secret, 2026-12-05).
- [ ] The API key is absent from `incus config show`, the guest disk (`grep -r` over `/etc`, `/home/agent`, `/work`) and the bundle manifest. Canary check 2026-12-05: absent from `incus config show` and the guest disk; the bundle manifest is M2.
- [ ] Bundle: scrub known secret values from collected logs (M2). The guest audit log records argv, so a key the agent expands into a command line (`curl -H "x-api-key: $KEY"`) would reach `audit.txt` on the host.
- [ ] Inside `sandy shell`, `HTTPS_PROXY` is set in a non-login process (`sh -c 'echo $HTTPS_PROXY'`).
- [ ] A planted `core.fsmonitor` in `/work/.git/config` does **not** execute on the host during `down`.

## Testing strategy

- **Unit** (`just test`): config validation, golden files for rendered ACL/nft/compose/devices, asciicast writer, log filter, command logic against a fake `InstanceServer`.
- **Integration:** `//go:build integration` tests run `up` → `verify` → `mount ro` → `down` against real Incus and Docker on a local machine (`just test-integration`). Not in CI (needs KVM).

## Risks

| Risk | Mitigation |
|---|---|
| v7 Go client incompatible with the 6.0 LTS daemon | M0 spike; fall back to Zabbly daemon or the v6 client |
| virtiofs hot remove / ro toggle unsupported on running VMs | M0 spike; fall back to stop → edit → start |
| Incus exposes exec env in events or operation metadata | M0 check; if so, document and prioritise proxy-side key injection (M4) |
| Proxy in the host netns pivots to LAN/Tailscale | `deny_ranges` in smokescreen + nft output chain on uid 64128 |
| Allowlist change drops open tunnels (smokescreen has no hot reload) | Accept ~1s blip; fixed by in-process reload in M4 |
| Shared allowlist must include build mirrors until per-VM ACLs exist | Keep the list to mirrors/registries only; `build` role in M4 |
| Forgotten rebuilds leave sandboxes unpatched | Weekly rebuild; `doctor` warns past `images_max_age` |
| `compose down` deletes proxy logs | CLI only ever uses `docker restart`; per-VM logs archived on `down` |

## Open questions

- ~~Is CGNAT denied by smokescreen by default?~~ Yes (M0).
- ~~Exact smokescreen release tag and digest.~~ `ghcr.io/stripe/smokescreen:v1.0.1@sha256:e62052a184ce5ef97c32b00a32583fc5376d4ca5d9ec941cf9a4566eef0556e8` (M0).
- ~~Does Incus echo exec env vars in events or operation metadata?~~ Yes (M0); accepted, see ADR 0010.
