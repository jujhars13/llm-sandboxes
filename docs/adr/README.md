# Architecture Decision Records

Short records of the significant design decisions in this project, in the format described in [ADR 0001](0001-record-architecture-decisions.md).

| # | Decision | Status |
|---|---|---|
| [0001](0001-record-architecture-decisions.md) | Record architecture decisions | Accepted |
| [0002](0002-incus-vms-as-the-isolation-boundary.md) | Incus VMs as the isolation boundary | Accepted |
| [0003](0003-default-deny-egress-through-a-host-proxy.md) | Default-deny egress through a host proxy | Accepted |
| [0004](0004-go-cli-using-the-incus-go-client.md) | Go CLI using the Incus Go client | Accepted |
| [0005](0005-yaml-config-one-file-per-sandbox.md) | YAML config, one file per sandbox | Accepted |
| [0006](0006-smokescreen-as-the-egress-proxy.md) | smokescreen as the egress proxy | Accepted |
| [0007](0007-run-the-proxy-in-docker-with-host-networking.md) | Run the proxy in Docker with host networking | Accepted |
| [0008](0008-virtiofs-for-shares-not-nfs.md) | virtiofs for shares, not NFS | Accepted |
| [0009](0009-clone-mode-for-git-mounts.md) | Clone mode for git mounts | Accepted |
| [0010](0010-secrets-by-reference-exec-env-only.md) | Secrets by reference, exec env only | Accepted |
| [0011](0011-host-side-observability-and-teardown-bundle.md) | Host-side observability and teardown bundle | Accepted |
| [0012](0012-golden-images-layered-versioned-cloud-init-built.md) | Golden images: layered, versioned, built with cloud-init | Accepted (harness layering superseded by 0013) |
| [0013](0013-claude-code-and-pi-installed-by-default.md) | Claude Code and pi installed by default | Accepted |
| [0014](0014-environment-injection-per-exec.md) | Environment injection per exec | Accepted |
| [0015](0015-git-tag-is-the-version.md) | The git tag is the version | Accepted |
| [0016](0016-interactive-access-through-sandy-shell.md) | Interactive access through `sandy shell`, no SSH | Proposed |

New ADRs: copy [template.md](template.md), take the next number, and add a row here. Don't edit an accepted ADR's decision; supersede it with a new one.
