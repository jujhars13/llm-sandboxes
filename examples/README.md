# Sample configuration

Example config for `sandy`, following [ADR 0005](../docs/adr/0005-yaml-config-one-file-per-sandbox.md) (config layout), [ADR 0012](../docs/adr/0012-golden-images-layered-versioned-cloud-init-built.md) (images) and [ADR 0013](../docs/adr/0013-claude-code-and-pi-installed-by-default.md) (default harnesses). `config/` has the same layout as `~/.config/sandy/`:

```
config/
├─ config.yaml              global: network, images, allowlist, sizes, harnesses, secrets
├─ sandboxes/
│  ├─ proj1.yaml            Codex image on a git repo (clone) + read-only dataset
│  ├─ claude-review.yaml    Claude Code reviewing code it can't modify (ro), default image
│  └─ scratch.yaml          minimal throwaway sandbox, all defaults
└─ images/                  cloud-init, one file per image layer
   ├─ base.yaml             sandy-base: OS, agent user, proxy, auditd, hardening
   ├─ default.yaml          sandy-default: Claude Code + pi (the default image)
   └─ codex.yaml            sandy-codex: optional, adds Codex
```

To start from these:

```bash
mkdir -p ~/.config/sandy && cp -r examples/config/. ~/.config/sandy/
```

Rules the CLI enforces (strict decoding, unknown keys are errors):

- Each sandbox `ip` is inside `network.cidr`, not the gateway, proxy or build IP, and unique across `sandboxes/`.
- `size` is a name from `sizes:` or an inline `{cpu, memory, disk}`.
- `harness` and `image` name entries in `config.yaml`; `image` is optional and defaults to `default_image`. The harness must be installed in that image (not checked yet: images don't declare which harnesses they contain).
- Mount sources exist, and no config file lives inside a mount source.
- Secret files must be mode 0600.
- `env:` can't set reserved names (`HOME`, `USER`, `LOGNAME`, `SHELL`, proxy variables) or secret-looking names (`*_KEY`, `*_TOKEN`, `*_SECRET`, …); those go in `secrets:`, which must name entries in `config.yaml` (ADR 0014).
- `allowlist_extra` is accepted but has no effect until per-VM proxy ACLs land (M4); `sandy` warns.

`internal/config` defines the schema, and a unit test loads these files, so they can't drift from it.
