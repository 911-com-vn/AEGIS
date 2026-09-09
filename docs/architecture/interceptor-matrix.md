# AEGIS Interceptor Capability Matrix (F12 D10)

> Test-enforced artifact: `tests/integration/interceptor_matrix_test.mjs`
> asserts that `selectInterceptor(engine)` agrees with this matrix.
> Adding an engine or capability without updating both the matrix and the
> test fails CI.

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

## Footnotes

- **wrapper** — the fallback strategy for unknown engines; no injection.
- **proxy** — loopback reverse proxy (OpenAI/Anthropic JSON bodies);
  `can_block` true.
- **hook** — Claude Code settings-file command hooks
  (`UserPromptSubmit` / `Stop`).
- **context-append** — `appendContext` injects the grounding dossier
  (`can_inject` true).
- **cancel** — the strategy can block/stop a run (`can_block` true).
