# 0012. Golden images: layered, versioned, built with cloud-init

- **Status:** Accepted. Harness layering superseded by [ADR 0013](0013-claude-code-and-pi-installed-by-default.md)
- **Date:** 2026-12-02

## Context

Every sandbox boots from a prebuilt image so `up` takes seconds and doesn't depend on the network. v1 has a single `sbx-golden` image built from `images:ubuntu/26.04/cloud` with one cloud-init file. That leaves several questions open:

- **Toolchains differ between projects.** Installing them at `up` is slow, needs a wider allowlist at runtime, and gives a different result every run.
- **Nothing is pinned.** The harness is installed at whatever version npm serves, and rebuilding overwrites the only image, so there's no rollback.
- **Running VMs get no updates.** Security patches only arrive through rebuilds.
- **Cloud-init is disabled in the golden image** (otherwise it would re-run in each sandbox and create a default sudo user). So per-sandbox settings can't be applied through cloud-init.

## Decision

### Base
- Start from `images:ubuntu/26.04/cloud`. It must be the `/cloud` variant, because only that ships cloud-init. Ubuntu is the only supported base for now.
- Images are built with **cloud-init only**: `sandy build <image>` launches a build VM, waits for `cloud-init status --wait`, writes `/etc/cloud/cloud-init.disabled`, stops the VM, publishes it and deletes the build VM. A failed or `degraded` cloud-init status fails the build.

### Layers
Images are declared in the global config. Each image starts either from a remote `base` or `from` another local image, and adds one cloud-init file:

```yaml
images:
  sandy-base:   {base: images:ubuntu/26.04/cloud, cloud_init: images/base.yaml}
  sandy-codex:  {from: sandy-base,  cloud_init: images/codex.yaml}
  sandy-claude: {from: sandy-base,  cloud_init: images/claude.yaml}
  sandy-go:     {from: sandy-codex, cloud_init: images/go-toolchain.yaml}
```

- **`sandy-base`:** the `agent` user (uid 1000, no default `ubuntu` user), proxy settings for apt and the shell, auditd and the audit rules, common tools (git, curl, ca-certificates, build-essential, python3, nodejs, ripgrep, jq) and the hardening below.
- **Harness images** (`sandy-codex`, `sandy-claude`): one harness each, installed at a pinned version (e.g. `npm install -g @openai/codex@x.y.z`).
- **Toolchain images:** per-project extras on top of a harness image.

A layer built `from` a local image re-enables cloud-init for its build only (removes `cloud-init.disabled`, runs `cloud-init clean`), then disables it again before publishing. Building an image rebuilds out-of-date parents first.

Cloud-init files are read from `~/.config/sandy/images/` and resolved relative to the config file. As with sandbox definitions ([ADR 0005](0005-yaml-config-one-file-per-sandbox.md)), they are never read from inside a mount source.

### Versioning and rollback
- Each build is published under a dated alias, `<image>/<YYYYMMDD-HHMM>`, and the plain alias (`sandy-codex`) is then moved to it. Sandboxes refer to the plain alias.
- The last N builds per image are kept (default 3); `sandy build --prune` deletes older ones that no instance uses.
- The teardown bundle's `manifest.json` already records the image fingerprint ([ADR 0011](0011-host-side-observability-and-teardown-bundle.md)), so every run traces to an exact build.
- Each image also gets Incus properties for the build time, the parent fingerprint and a hash of its cloud-init file, so `doctor` can tell when an image is stale or its cloud-init has changed.

### Rebuilds
- Rebuild weekly and whenever a pinned version changes. `doctor` warns when an image is older than `images_max_age` (default 7 days).
- Running sandboxes are not patched in place. To pick up updates, recreate the sandbox (`down` + `up`).

### Hardening in `sandy-base`
- `sudo` is removed (not just unconfigured), root's password is locked, and openssh-server and snapd are absent.
- `incus-agent` stays: `exec`, `file pull` and the audit stream depend on it.
- No secrets, keys or tokens are ever written into an image ([ADR 0010](0010-secrets-by-reference-exec-env-only.md)).

### Per-sandbox settings go through Incus, not cloud-init
Because cloud-init is disabled in every published image, the CLI applies per-sandbox settings as Incus config at create time:

- the static IP, as `ipv4.address` on the NIC device (a DHCP reservation on the managed bridge)
- CPU, memory and disk limits
- mounts, as disk devices

Anything that has to change inside the guest per sandbox is done with a root `exec` after boot, and kept to a minimum.

### Build-time network
Build VMs use the same proxy and nft rules as sandboxes. They don't get a static IP from a sandbox file; they use a reserved build address (default `10.88.0.2`). Until per-VM ACLs exist (M4, [ADR 0006](0006-smokescreen-as-the-egress-proxy.md)), the mirrors and registries a build needs must be in the shared allowlist. Once per-VM ACLs exist, they move to a `build` role so running sandboxes don't get them.

## Alternatives considered

| Option | Why not (for now) |
|---|---|
| One golden image for everything | Every project pays for every toolchain; harnesses can't be versioned separately |
| Install toolchains at `up` | Slow, needs a wider runtime allowlist, not repeatable |
| distrobuilder | Byte-reproducible images, but more machinery than a cloud-init build needs. Upgrade path if reproducibility becomes a requirement |
| Packer | Extra tool, and its Incus plugin does essentially what `sandy build` does |
| Nix / microvm.nix | Most reproducible, but a different stack from Incus images |
| Canonical's official cloud images | Possible as an alternative `base`; nothing in this design depends on which remote serves the base |

## Consequences

- `up` stays fast and offline, and project toolchains are reproducible.
- A bad build can be undone by pointing the alias back at the previous dated build.
- Disk use grows with the number of layers and kept builds; pruning keeps it bounded.
- Patches only land through rebuilds, so a forgotten rebuild leaves sandboxes unpatched. `doctor` makes that visible but doesn't enforce it.
- Until M4, the shared allowlist must include build-time mirrors, which widens what running sandboxes can reach.
- Debian 13 (`images:debian/13/cloud`) is the planned second base. Its cloud-init differs only in package names and the `apt:` block. Other distros wait for a real need.

## To validate

- `cloud-init clean` followed by a re-run on an image built `from` another local image behaves like a first boot (users, write_files, runcmd), with no leftovers from the parent's run.
- Setting `ipv4.address` on the NIC gives the VM that address over DHCP on `sandybr0`.
- Removing the `sudo` package doesn't break cloud-init, auditd or `incus-agent`.
