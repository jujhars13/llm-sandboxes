# 0014. Environment injection per exec

- **Status:** Accepted (Incus event/metadata exposure to be checked in M0)
- **Date:** 2026-12-02
- **Extends:** [ADR 0010](0010-secrets-by-reference-exec-env-only.md), which covers secrets only

## Context

Processes in a sandbox need environment variables from several places: fixed values (`HOME`, `TERM`), proxy settings, harness settings ([ADR 0013](0013-claude-code-and-pi-installed-by-default.md)), project settings, and secrets. Incus offers several ways to get them into a VM, and each persists or exposes them differently. Mixing mechanisms makes it hard to say where a value came from or where it might have leaked to.

## Decision

**One mechanism for all variables:** sandy builds the complete environment on the host for every exec, and sends it in the `Environment` field of the Incus `InstanceExecPost` request over the unix socket. Nothing is written to instance config, cloud-init, the image or the guest filesystem.

### Layers
Built in this order; later layers override earlier ones:

| # | Layer | Source | Overridable |
|---|---|---|---|
| 1 | Base | fixed by sandy: `HOME=/home/agent`, `USER=agent`, `LOGNAME`, `SHELL`, `PATH`, `LANG`, `TERM` (from the host terminal) | `PATH`, `LANG`, `TERM` only |
| 2 | Proxy | `network.proxy`: `HTTP_PROXY`, `HTTPS_PROXY`, `http_proxy`, `https_proxy`, `NO_PROXY`, `no_proxy` | No |
| 3 | Harness | `harnesses.<h>.env` in the global config | Yes |
| 4 | Sandbox | `env:` in the sandbox file | Yes |
| 5 | Secrets | `harnesses.<h>.secrets` + `secrets:` in the sandbox file, values resolved at exec time | n/a |

### Sandbox file fields
```yaml
env:                          # non-secret only
  GOFLAGS: -mod=mod
secrets: [GITHUB_TOKEN]       # names; added to the harness's own secrets
```

### Rules
- **Reserved names are rejected** in layers 3–4: `HOME`, `USER`, `LOGNAME`, `SHELL` and every proxy variable. A config mistake can't route traffic around the proxy or move the agent's home.
- **No secret-looking names in `env:`.** Names matching `*_KEY`, `*_TOKEN`, `*_SECRET`, `*_PASSWORD` or `*_CREDENTIALS` fail validation, with a hint to use `secrets:`.
- **Secret names must exist** in the global `secrets:` sources. Values are read from the keyring or a 0600 file immediately before the exec, held only in memory, and never logged. A secret name in two layers is an error, not an override.
- **Names and values are validated:** POSIX names, no NUL bytes, no newlines in names.
- **Which execs get what:**

  | Exec | Layers |
  |---|---|
  | `sandy run <name> [harness]` | 1–5, for that harness |
  | `sandy shell <name>` | 1–5, for the sandbox's default harness; `--no-secrets` drops layer 5 |
  | Root execs (audit stream, `verify` setup steps, bundle collection) | 1 only |

- **Recorded, but not the values:** the bundle's `manifest.json` lists the env names and values from layers 3–4 and secret *names* only, so a run can be reproduced without leaking anything.
- `/etc/profile.d/proxy.sh` in `sandy-base` stays as a fallback for login shells, but nothing relies on it.

## Alternatives considered

| Mechanism | Why not |
|---|---|
| `incus exec --env K=V` (shell-out) | Values in argv, readable by any local user via `/proc/*/cmdline` (the v1 leak) |
| Incus `environment.*` instance config | Stored in the Incus database and backups, shown by `incus config show`; doesn't reach processes started outside sandy. Usable for non-secrets, but a second mechanism isn't worth it |
| cloud-init | Disabled after the image build ([ADR 0012](0012-golden-images-layered-versioned-cloud-init-built.md)); anything there is baked into the image |
| Files in the guest (`/etc/environment`, `~/.bashrc`, `.env` in `/work`) | Persist on disk, in snapshots and in published images; files in `/work` also come back to the host |

## Consequences

- Every variable a process saw can be explained from config plus layer order, and the manifest records it.
- Secrets stay out of host process lists, the Incus database, images, snapshots and the guest disk.
- **Secrets are still visible to the agent.** The harness and every child process inherit them, so the agent can read `/proc/self/environ`, print a key (which then lands in the asciicast) or send it to an allowlisted host. Exec injection can't fix that; keeping the key out of the VM entirely is M4 (the proxy adds it to outgoing requests). Until then, use scoped, short-lived keys where providers allow it, and keep the bundle directory 0700.
- Processes not started by sandy (systemd units, cron in the guest) get no sandy environment. That's intended: the agent only runs under sandy's execs.

## To validate (M0)

- Whether `incus monitor` events, operation metadata or incus-agent logs echo exec `Environment`. If they do, document it and bring forward the proxy-side key work.
