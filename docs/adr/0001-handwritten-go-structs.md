# ADR-0001: Hand-written Go structs for cross-cutting schemas (defer codegen)

**Status:** Accepted
**Date:** 2026-09-06
**Decider:** AEGIS tech lead
**Spec:** §F0.4

## Context

Spec §1.2 calls for generated Go types from JSON Schemas to keep Go and
TypeScript/Dart types in lockstep with one source of truth.

In F0 we have four schemas (`envelope`, `principal`, `capability_token`,
`audit_event`). The expected total schemas over 36 weeks is maybe 30. Each
schema is ~50–200 lines.

## Options

1. **Full codegen with `invopop/jsonschema` + `quicktype`** — every commit
   regenerates Go/TS/Dart types. CI runs gen + diff + build.
2. **Hand-written Go structs** matching the JSON Schemas, validated by
   round-trip tests. Defer codegen until schema count > 10 or first divergence
   appears.
3. **Hand-written everything (Go, TS, Dart)** — simplest, but drifts.

## Decision

**Option 2.**

Hand-written Go structs for F0–F2. Triggers to revisit:
- Schema count exceeds 10.
- A round-trip test catches a divergence between schema and struct.
- We onboard TypeScript or Dart consumers (admin console, mobile) — at which
  point codegen becomes valuable.

## Consequences

- Pro: No tooling ramp-up; team can start writing Go immediately.
- Pro: Round-trip tests catch divergence in F0 already.
- Con: When we eventually turn on codegen, will need a one-time parity sweep.
- Con: TS/Dart types still hand-written (but we don't ship TS/Dart until F4+).
