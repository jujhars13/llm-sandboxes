# 0001. Record architecture decisions

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

This is a security tool. Many of its choices (what the proxy can reach, where git runs, how secrets travel) only make sense with the threat that motivated them. That reasoning currently lives in personal notes and will be lost if it isn't kept next to the code.

## Decision

Keep lightweight ADRs in `docs/adr/`, numbered sequentially, using [template.md](template.md): context, decision, alternatives, consequences. Accepted ADRs are not rewritten; a changed decision gets a new ADR that supersedes the old one.

## Consequences

- Reviewers can check a change against the threat model it is meant to uphold.
- Decisions still marked as needing validation in M0 (see [PLAN.md](../../PLAN.md)) may be superseded once tested.
