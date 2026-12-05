# Sandy llm-sandboxes

<p align="center"><img src="docs/images/sandy.svg" alt="sandy, a squirrel peeking out of a locked box" width="128"></p>

**sandy** runs LLM coding harnesses (Claude Code and pi by default, Codex optional) inside disposable, locked-down KVM virtual machines, with everything they do recorded on the host.

> **Status: design only.** Nothing here has been built or tested yet. See [PLAN.md](PLAN.md) for the milestones and [docs/adr/](docs/adr/) for the decisions behind the design.

## Goals

- **Safe:** the agent runs as an unprivileged user in a full VM (QEMU/KVM via Incus), not a container.
- **Constrained:** default-deny networking. The only way out is an HTTP(S) proxy on the host with a domain allowlist. No DNS, no routing, no NAT.
- **Observable:** proxy logs, live-streamed auditd events, an asciicast of every session and a diff of the work, all captured from the host where the agent can't edit them.
- **Repeatable:** versioned golden images built with cloud-init, one YAML file per sandbox, and a single `sandy` CLI for the whole lifecycle.

## How it works

```
 host (Ubuntu 26.04)
 ├─ sandy (Go CLI) ── Incus unix socket ── VMs
 │                   └─ docker compose ──── sandy-proxy
 ├─ sandy-proxy container: smokescreen, network_mode: host, listens 10.88.0.1:3128 only
 │     uid 64128, read-only rootfs, cap_drop ALL, pinned resolvers, deny private ranges
 ├─ nftables "inet sandy": sandybr0 → only DHCP + host:3128;
 │     output chain stops the proxy uid reaching LAN/Tailscale
 └─ sandybr0 10.88.0.1/24 (NAT off, IPv6 off)
      └─ VM, static IP per sandbox, user agent uid 1000, no sudo
           ├─ /work ← virtiofs, normally a per-sandbox git clone
           └─ auditd → streamed live to the host by a root exec
```

| Concern | Mechanism |
|---|---|
| Images | Layered, versioned golden images built with cloud-init from `images:ubuntu/26.04/cloud`; Claude Code and pi in every VM ([ADR 0012](docs/adr/0012-golden-images-layered-versioned-cloud-init-built.md), [ADR 0013](docs/adr/0013-claude-code-and-pi-installed-by-default.md)) |
| VM lifecycle | [Incus](https://linuxcontainers.org/incus/) driven through its Go client ([ADR 0002](docs/adr/0002-incus-vms-as-the-isolation-boundary.md), [ADR 0004](docs/adr/0004-go-cli-using-the-incus-go-client.md)) |
| Egress | Host nftables + [smokescreen](https://github.com/stripe/smokescreen) allowlist proxy ([ADR 0003](docs/adr/0003-default-deny-egress-through-a-host-proxy.md), [ADR 0006](docs/adr/0006-smokescreen-as-the-egress-proxy.md), [ADR 0007](docs/adr/0007-run-the-proxy-in-docker-with-host-networking.md)) |
| File sharing | Incus virtiofs disk devices ([ADR 0008](docs/adr/0008-virtiofs-for-shares-not-nfs.md)) |
| Code changes | Per-sandbox `git clone --local`, fetched back on teardown ([ADR 0009](docs/adr/0009-clone-mode-for-git-mounts.md)) |
| Environment and secrets | Built on the host in fixed layers and sent with each exec over the Incus socket; secrets referenced by name ([ADR 0010](docs/adr/0010-secrets-by-reference-exec-env-only.md), [ADR 0014](docs/adr/0014-environment-injection-per-exec.md)) |
| Audit trail | Host-side capture: proxy JSON logs, auditd stream, asciicast, diff ([ADR 0011](docs/adr/0011-host-side-observability-and-teardown-bundle.md)) |

## Planned usage

```bash
sandy setup                   # renders the nft table + unit, prints the sudo steps to install them
sandy proxy up|status|restart # sandy-proxy (smokescreen); `up` also starts it
sandy doctor                  # read-only health checks
sandy build sandy-default     # build (and its parents if stale), publish as sandy-default/<date>

sandy up proj1                # reads ~/.config/sandy/sandboxes/proj1.yaml
sandy run proj1               # runs the sandbox's harness (claude), recorded
sandy run proj1 pi            # or another installed harness
sandy shell proj1             # interactive shell as the agent user, recorded
sandy verify proj1            # runs the security checklist inside the VM
sandy logs proj1 -f           # proxy + audit logs
sandy down proj1              # collects the bundle, then deletes the VM
```

### Configuration

Full commented samples are in [examples/](examples/).

Global settings live in `~/.config/sandy/config.yaml`:

```yaml
network:   {bridge: sandybr0, cidr: 10.88.0.0/24, proxy: 10.88.0.1:3128}
images:                                         # each layer = parent + one cloud-init file
  sandy-base:    {base: images:ubuntu/26.04/cloud, cloud_init: images/base.yaml}
  sandy-default: {from: sandy-base,    cloud_init: images/default.yaml}   # Claude Code + pi, pinned
  sandy-codex:   {from: sandy-default, cloud_init: images/codex.yaml}     # optional Codex layer
default_image: sandy-default
images_max_age: 7d                              # doctor warns on older images
allowlist: [api.anthropic.com, api.openai.com, auth.openai.com, chatgpt.com, registry.npmjs.org,
            pypi.org, files.pythonhosted.org, archive.ubuntu.com, security.ubuntu.com]
sizes:     {default: {cpu: 4, memory: 8GiB, disk: 30GiB}, big: {cpu: 8, memory: 16GiB}}
harnesses:
  claude: {cmd: [claude], secrets: [ANTHROPIC_API_KEY],
           env: {DISABLE_AUTOUPDATER: "1", CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1"}}
  pi:     {cmd: [pi], secrets: [ANTHROPIC_API_KEY]}
  codex:  {cmd: [codex, --full-auto], secrets: [OPENAI_API_KEY]}     # needs image: sandy-codex
secrets:
  ANTHROPIC_API_KEY: {keyring: sandy/anthropic}   # or {file: ...}, must be 0600
  OPENAI_API_KEY:    {keyring: sandy/openai}
  GITHUB_TOKEN:      {keyring: sandy/github}
```

> **Note:** secret values never appear in argv, instance config or files in the VM, but Incus includes the exec environment in its operation metadata and events. Anyone in `incus-admin` (root-equivalent) running `incus monitor` while a session starts will see them ([ADR 0010](docs/adr/0010-secrets-by-reference-exec-env-only.md)).

Each sandbox is one file in `~/.config/sandy/sandboxes/<name>.yaml`:

```yaml
name: proj1
image: sandy-default           # optional; default_image is used if omitted
size: default                  # or inline {cpu: 8, memory: 16GiB}
ip: 10.88.0.21                 # static, so proxy logs map to exactly one VM
harness: claude                # default for `sandy run`; any installed harness can be named
mounts:
  - {source: ~/code/proj1, path: /work, mode: clone}     # clone | rw | ro
  - {source: ~/datasets/x, path: /data, mode: ro}
env: {GOFLAGS: -mod=mod}       # non-secret; added to the exec environment
secrets: [GITHUB_TOKEN]        # extra secret names, on top of the harness's
snapshot_before_run: true
ephemeral: false
```

Images are built once and never patched in place. Per-sandbox settings (IP, limits, mounts) are applied as Incus config, because cloud-init is disabled in published images. Config and cloud-init files are never read from inside a mount source, so the agent can't widen its own allowlist for the next run.

## Requirements

- Linux host with `/dev/kvm` (developed on Ubuntu 26.04)
- Incus (with QEMU, OVMF and `virtiofsd`)
- Docker with Compose
- nftables
- Go and [just](https://github.com/casey/just) (to build the CLI)

## Development

```bash
just build              # build ./bin/sandy
just test               # unit tests
just test-integration   # needs KVM, Incus and Docker on this machine
just lint               # golangci-lint
just install            # install sandy to ~/.local/bin
just snapshot           # local goreleaser dry run into ./dist
```

### Releasing

The git tag is the version; nothing in the source holds one ([ADR 0015](docs/adr/0015-git-tag-is-the-version.md)).

```bash
just release 0.2.0        # or 0.3.0-rc.1
```

This refuses unless you're on a clean `main` that matches `origin/main`, the version is semver and newer than the last tag, and `just ci` passes. It then pushes an annotated `v0.2.0` tag. The Release workflow checks the tag is on `main` and that the binary reports the tag's version, then publishes linux amd64/arm64 tarballs with checksums, an SBOM and a build provenance attestation (`gh attestation verify <file> --repo jujhars13/llm-sandboxes`).

One-off GitHub setup, so release tags can't be moved or deleted: **Settings → Rules → Rulesets → New tag ruleset**, target `refs/tags/v*`, enforcement **Active**, with **Restrict creations**, **Restrict updates** and **Restrict deletions** on, and yourself (the repository admin role) in the bypass list so `just release` can still create tags.

## Repository layout (planned)

```
cmd/sandy/          CLI wiring (kong)
internal/config     global + per-sandbox load/validate
internal/incusx     thin wrapper over the Incus InstanceServer
internal/mounts     devices, hot add/rm/ro, clone/fetch
internal/term       raw mode, resize, asciicast writer
internal/proxy      compose up/ps/restart, ACL render, log reader
internal/logs       teardown bundle, audit stream
internal/env        layered exec environment (ADR 0014)
internal/secrets    keyring/file
internal/doctor     doctor + verify
assets/             embedded compose.yaml, smokescreen config, sandy.nft, cloud-init
docs/adr/           architecture decision records
examples/config/    sample ~/.config/sandy (global config, sandboxes, image cloud-init)
justfile            build, test, lint, install recipes
```

## Naming

The CLI is `sandy`, and everything it creates on the host uses the same name: bridge `sandybr0`, nft table `inet sandy`, container `sandy-proxy`, compose project `sandy`, images `sandy-*`, branches `sandy/<name>`, and paths `~/.config/sandy`, `~/.local/state/sandy` and `/etc/sandy`. This keeps it clear of Docker's `sbx` and of other tools named `sandbox`.

## Known limitations

- **Allowlisted domains are still exfiltration channels**, GitHub especially. Keep the allowlist short.
- **The API key lives in the VM** until M4 moves it into the proxy.
- **Every VM shares one proxy ACL** until the custom proxy in M4 adds per-VM ACLs.
- **SSH git remotes don't work.** Only HTTPS through the proxy, by design.

## License

[MIT](LICENSE)
