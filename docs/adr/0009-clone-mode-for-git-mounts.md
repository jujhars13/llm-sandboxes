# 0009. Clone mode for git mounts

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

v1's `down` runs `git diff` on the host against a repo the agent could write to. That is host code execution: a planted `core.fsmonitor`, `diff.external` or `.gitattributes` textconv runs on the host during `down`, and planted hooks fire the next time the user runs git there.

## Decision

- **`mode: clone` (default for repos):** `git clone --local` (hardlinked, cheap) into `~/.local/state/sandy/wt/<name>` on branch `sandy/<name>`, and mount that as `/work`. On `down`, `git fetch` that branch into the real repo and diff there. Fetching doesn't run the clone's hooks or read its config. Keep the clone until explicitly pruned.
- **`mode: rw`:** allowed, but every host git invocation on it runs with `-c core.fsmonitor= -c core.hooksPath=/dev/null --no-ext-diff --no-textconv`.
- **`mode: ro`:** for data.

## Alternatives considered

- **`git worktree`:** its `.git` file points at the host gitdir, which isn't mounted in the guest, so git inside the VM breaks.
- **Hardened flags only:** easy to miss a vector (new config keys, other tools such as editors or prompts that run git in that directory).

## Consequences

- The user's real repo is never written by the agent; changes arrive as a branch to review and merge.
- Extra disk per sandbox is small (hardlinks), but clones accumulate until pruned.
- `verify` includes a planted-`core.fsmonitor` test.
