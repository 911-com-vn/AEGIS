# AEGIS Interceptor Capability Matrix (F12 D10)

> **Test-enforced artifacts:**
> - `tests/integration/interceptor_matrix_test.mjs` — `selectInterceptor(engine)`
>   agrees with the capability table below.
> - `tests/integration/dispatch_plan_test.mjs` — the daemon actually RUNS what
>   the table declares, and falls back loudly when it cannot.
>
> Adding an engine or capability without updating the matrix and the tests
> fails CI.

## Capability (what a strategy can do)

Engines × capabilities. ✓ = supported, — = not supported.

| Engine | wrapper | proxy | hook | context-append | cancel |
|--------|:-------:|:-----:|:----:|:--------------:|:------:|
| claude | — | — | ✓ | ✓ | — |
| codex | — | ✓ | — | ✓ | ✓ |
| qodercli | — | ✓ | — | ✓ | ✓ |
| opencode | — | ✓ | — | ✓ | ✓ |
| agy | — | ✓ | — | ✓ | ✓ |
| anthropic-apikey | — | ✓ | — | ✓ | ✓ |
| default | ✓ | — | — | — | — |

## Execution (what the daemon actually deploys)

**A capability is not a deployment.** This table describes what each strategy
*could* do. `planDispatch(engine)` in `node-daemon/interceptors/select.mjs` says
what the daemon *will* do on the next dispatch, and `daemon.mjs` derives its
behaviour from that — never from the capability table directly.

| Strategy | Deployed | Notes |
|---|:---:|---|
| `wrapper` | **yes** | Parses agent stdout; every engine produces it. |
| `hook` | **yes** | Claude staging merges the hooks into `settings.json`. Partial by design — see below. |
| `proxy` | **no** | Nothing runs a proxy, and the URL cannot work from a container. |

When an engine declares a strategy that is **not** deployed, the plan falls back
to `wrapper`, **drops the strategy's env entirely**, and logs a warning naming
the engine. Dropping the env is the safety-critical half: forwarding
`OPENAI_BASE_URL=http://127.0.0.1:18080/proxy` would point `codex` at a proxy no
process runs, turning a working engine into one that fails every model call.

### Why `proxy` is not deployed

1. `startProxy()` has **no production caller** — nothing listens on 18080.
2. `PROXY_URL` is `127.0.0.1`, which **inside a container is the container**
   itself. A container-placed engine would need `host.docker.internal` or the
   bridge gateway. Four of the five proxy engines are container- or
   host-placed, so this is not a detail.

Until both are fixed, `proxy` stays a declared capability, and every proxy
engine runs the wrapper — out loud, not silently.

### What the `hook` strategy does and does not cover

Covered today: **`UserPromptSubmit`** injects the grounding dossier
(`can_inject: true`), which is what the matrix claims for claude.

Covered now: a hook-originated **event** (`Stop` → `turn_event`) is written to a
JSONL feed under the sessions volume and folded into the envelope via
`node-daemon/hook_events.mjs` (`handleHookEventLine`/`startHookEventTail`), so a
hook Stop reaches the run's stream — see
[`AEGIS_PLATFORM_ARCHITECTURE.md`](AEGIS_PLATFORM_ARCHITECTURE.md) §11.5.2.

## Footnotes

- **wrapper** — parses agent stdout into TurnEvents; the fallback for any
  engine, and the only strategy that works everywhere.
- **proxy** — loopback reverse proxy (OpenAI/Anthropic JSON bodies);
  `can_block` true. Declared only.
- **hook** — Claude Code settings-file command hooks
  (`UserPromptSubmit` / `Stop`), installed by
  `claude_staging.mergeClaudeHooks`.
- **context-append** — `appendContext` injects the grounding dossier
  (`can_inject` true).
- **cancel** — the strategy can block/stop a run (`can_block` true).
