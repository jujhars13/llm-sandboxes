# 0002. Incus VMs as the isolation boundary

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

LLM harnesses run arbitrary commands with full autonomy. We need a boundary that holds even if the agent finds a local privilege escalation, that boots quickly, supports file sharing, snapshots and cloud-init, and can be created and destroyed many times a day.

## Decision

Run each sandbox as an **Incus virtual machine** (QEMU/KVM). The agent runs as an unprivileged user (`agent`, uid 1000) with no sudo; root in the guest is reachable only via `incus exec` from the host. VMs boot from a golden image built once with cloud-init and published with `incus publish`.

## Alternatives considered

| Option | Why not |
|---|---|
| Containers (Docker, Incus system containers) | Shared kernel; one kernel bug away from the host |
| Terraform (libvirt provider) | State model suits long-lived infrastructure, not VMs churned many times a day |
| Vagrant (vagrant-libvirt) | Slow and largely unmaintained |
| Firecracker | No virtiofs; files must go through block devices |
| Cloud Hypervisor / microvm.nix / Lima | Viable, but more plumbing or less polished on Linux than Incus |
| Vendor sandboxes (Codex Landlock/seccomp, devcontainers, E2B) | Lighter but weaker or hosted elsewhere; not a VM boundary under our control |

## Consequences

- Needs `/dev/kvm`; Linux hosts only.
- Incus gives snapshots, copy-on-write clones, virtiofs and a REST API natively.
- Guest-side controls (auditd) are tamper-resistant only because the agent isn't root. A guest root escalation would let it tamper with in-guest logging, which is why logs stream to the host ([ADR 0011](0011-host-side-observability-and-teardown-bundle.md)).
