# 0016. Interactive access through `sandy shell`, no SSH

- **Status:** Proposed
- **Date:** 2026-12-05

## Context

People expect a `vagrant ssh` or `docker exec -ti <id> bash` way into a sandbox. The question is whether that needs a real SSH server, as `vagrant ssh` uses.

What already exists or is already decided:

- `sandy shell <name>` opens a login shell as the agent user over the Incus exec API, with a PTY and window resize (M1). It works like `docker exec -ti … bash`, with the same environment layers as `run` ([ADR 0014](0014-environment-injection-per-exec.md)).
- `sandy-base` removes `openssh-server` ([ADR 0012](0012-golden-images-layered-versioned-cloud-init-built.md)). The only way in is `incus-agent`, which needs no network listener, no keys and no open port. Access is controlled by the Incus socket, which is `incus-admin` and therefore root-equivalent.
- The sandbox network is default-deny ([ADR 0003](0003-default-deny-egress-through-a-host-proxy.md)). The host can reach a VM on `sandybr0`, but nothing is meant to listen there.

The risks of a classic SSH setup are concrete here:

- **Agent forwarding** would hand the agent the user's host SSH keys.
- **Remote forwarding (`-R`)** and tunnels would give the VM a path to host or LAN services that bypasses the proxy.
- **A listening sshd** in the guest is another service, with its own keys, for the agent (root in the guest) to reconfigure.

## Decision

### 1. `sandy shell` is the `vagrant ssh` equivalent
- Add **`sandy ssh <name>`** as an alias of `sandy shell <name>`, for muscle memory.
- Add **`--root`**: a root login shell with the base environment layer only, so no harness env and no secrets. For debugging the image. It is logged and recorded like any other shell.
- Shells are recorded (asciicast) once the M2 recorder lands, so interactive access is in the teardown bundle like `run`.

### 2. No SSH
There is no SSH server, listener or tunnel. There are no IDE remote connections (VS Code Remote-SSH, JetBrains Gateway): code is edited on the host through the `rw` and `clone` mounts, and the agent works in the VM. `openssh-server` stays out of the image, as ADR 0012 says.

### 3. Ports, later and only if needed
If a dev server in the VM ever has to be reached from the host, use an Incus `proxy` device that listens on host loopback only (`sandy forward <name> <port>`), not SSH port forwarding.

### Phasing
`ssh` alias and `--root` in M2.

## Alternatives considered

| Option | Why not |
|---|---|
| sshd listening on the VM's bridge IP | A network listener and host keys in the guest; the agent (guest root) can reconfigure it; the access path is separate from the audited exec path |
| SSH tunnelled over exec (`ProxyCommand sandy ssh-proxy`, `sshd -i`, no listener) | Only needed for IDE remotes and `scp`/`rsync`. IDE remotes aren't wanted, files move through mounts, and it would bring `openssh-server` back into the image |
| `incus exec` / `incus file` directly | Works, but bypasses sandy's env layers, recording and the managed-instance guard |
| Tailscale SSH or similar inside the guest | Needs egress to a coordination server and puts the VM on a tailnet, which defeats ADR 0003 |

## Consequences

- One access path, the Incus exec API, for every interactive session, so audit and recording cover it.
- The image keeps no SSH server, keys or listener; `verify` checks nothing listens in the guest (`ss -ltn`).
- No IDE remotes. Editing happens on the host via mounts; anything that needs a real SSH endpoint gets a new ADR.
