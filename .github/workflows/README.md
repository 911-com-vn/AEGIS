# GitHub Actions

CI runs on every push and pull request to `main`:

1. **T9 lint first** — fails fast if any forbidden org-specific token appears in
   core code (`internal/`, `cmd/`, `node-daemon/`, `schemas/`).
2. **Unit + integration tests** — `make test` runs all `go test -race`.
3. **Build verification** — `go build ./...` ensures everything compiles.

Adding a new phase: extend the test matrix here only if the phase introduces
a new tooling requirement (Node for F1, Docker for F4).
