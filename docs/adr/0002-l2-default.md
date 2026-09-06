# ADR-0002: Build for L2 (installable product), not L1 (internal-only)

**Status:** Accepted
**Date:** 2026-09-06
**Decider:** AEGIS tech lead
**Spec:** §0.3, §1.6, §27.1

## Context

Spec §27.1 defines three deployment levels:
- **L1** (internal dogfood): 30 weeks. Uses super_app as the frontend.
- **L2** (installable product): 36 weeks. Includes Admin Console, Bootstrap,
  DataSource/Pack split, Identity Adapter generic.
- **L3** (multi-tenant SaaS): L2 + ~3–4 months.

The 6-week L2 overhead buys exactly one thing: the right to install AEGIS in
organizations that don't already have a `super_app` to act as frontend.

## Decision

Build for **L2** by default.

If the team's roadmap for the next 12 months does NOT include installing AEGIS
at another organization, **revisit this decision** before F4 starts. Dropping
to L1 saves 6 weeks and removes F3b (Bootstrap) and F5b (Admin Console).

## Consequences

- Pro: AEGIS is portable; we can sell or open-source it without rewriting.
- Pro: Forces Core/Pack split from day one (N6 hygiene).
- Con: +6 weeks timeline.
- Con: F3b (Bootstrap) requires `aegis init` design effort early.
- Con: F5b (Admin Console) is significant frontend work.

## When to revisit

- Before F4 kickoff (review whether another-org install is actually on roadmap).
- After F4 ships and dogfood demonstrates value (decision is cheaper to revisit
  with real users).
