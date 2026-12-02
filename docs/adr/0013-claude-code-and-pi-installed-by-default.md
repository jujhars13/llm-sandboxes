# 0013. Claude Code and pi installed by default

- **Status:** Accepted
- **Date:** 2026-12-02
- **Supersedes:** the "one harness per image" layering in [ADR 0012](0012-golden-images-layered-versioned-cloud-init-built.md). The rest of ADR 0012 still stands.

## Context

ADR 0012 put each harness in its own image (`sandy-codex`, `sandy-claude`) so harness versions could move independently. In practice we want **Claude Code** and **pi** available in every sandbox without picking an image first, and to be able to switch between them in the same VM on the same `/work`.

## Decision

### Image layers
```
sandy-base      OS, agent user, proxy, auditd, hardening        (rarely changes)
└─ sandy-default  + Claude Code + pi, pinned                     (default image)
   ├─ sandy-codex   + Codex, pinned                              (optional)
   └─ toolchain images (e.g. sandy-go)
```

- **`sandy-default`** adds the two default harnesses, each pinned with npm:
  - Claude Code: `@anthropic-ai/claude-code` (command `claude`, needs Node ≥ 22)
  - pi: `@earendil-works/pi-coding-agent` (command `pi`). Renamed upstream from `@mariozechner/pi-coding-agent`, which is deprecated at 0.73.1; pinned at 1.7.0 after the M0 check (2026-12-02).
- Harnesses live in a layer of their own rather than in `sandy-base`. Harness versions change far more often than the OS layer, so bumping one rebuilds only `sandy-default` and its children.
- **Codex** stays available as an optional `sandy-codex` layer built `from: sandy-default`.
- The global config sets `default_image: sandy-default`, and a sandbox file may omit `image`.
- `harness:` in a sandbox file is the default for `sandy run <name>`. `sandy run <name> pi` picks another installed harness.

### Harness config
Harness entries gain an `env` map for **non-secret** environment, set on the exec alongside secrets:

```yaml
harnesses:
  claude:
    cmd: [claude]
    secrets: [ANTHROPIC_API_KEY]
    env: {DISABLE_AUTOUPDATER: "1", CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1"}
  pi:
    cmd: [pi]
    secrets: [ANTHROPIC_API_KEY]      # whichever provider pi is set to use
```

- **Auto-update is off.** The version is pinned in the image, and an in-VM update would silently diverge from the image fingerprint in the bundle (and needs hosts not on the allowlist).
- **Nonessential traffic is off** for Claude Code, so telemetry and error reporting don't need allowlisting and don't hang on the proxy's deny.
- pi talks directly to its configured provider's API. Its secrets list names the key for that provider. The default is Anthropic.

## Alternatives considered

- **Both harnesses in `sandy-base`:** every harness bump would rebuild the base and everything on it.
- **Keep one harness per image (ADR 0012):** needs an image choice per sandbox and can't switch harness in a VM.
- **Claude Code's native installer instead of npm:** downloads from a host outside the package registries, which would widen the build allowlist. npm keeps everything on `registry.npmjs.org`, pinned the same way as pi and Codex.

## Consequences

- Every sandbox can run `claude` or `pi` with no extra config. Codex needs `image: sandy-codex`.
- Both harnesses' API hosts must be on the shared allowlist (`api.anthropic.com`).
- Two harnesses in one VM means both are present even when only one runs. The extra attack surface is small (they are just CLIs) but it is non-zero.
- A version bump for either harness rebuilds `sandy-default` and its children.

## To validate (M0)

- Ubuntu 26.04's `nodejs` package is ≥ 22, or `sandy-base` needs another Node source (which would need allowlisting).
- `npm install -g @anthropic-ai/claude-code` fetches only from `registry.npmjs.org` (its native binary comes as a platform package).
- Both harnesses work through `HTTPS_PROXY` with no DNS in the guest.
- `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` leaves no denied requests in the proxy log during a normal session.
- Which login flows each harness needs if a subscription is used instead of an API key (feeds into the harness-auth ADR).
