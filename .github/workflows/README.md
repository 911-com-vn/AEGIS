# GitHub Actions

CI runs on every push and pull request to `main`:

1. **T9 lint first** — fails fast if any forbidden org-specific token appears in
   core code (`internal/`, `cmd/`, `node-daemon/`, `schemas/`).
2. **Unit + integration tests** — `make test` runs all `go test -race`.
3. **Build verification** — `go build ./...` ensures everything compiles.

Every job runs on GitHub's own machines, which are free for a public repository.
Do not move them to a self-hosted runner while the repository is public: a pull
request from a fork could then run its code on that machine.

`scripts/ci-plan.sh` first chooses the jobs that the change needs: a change to
documents or to the console skips the database and end-to-end jobs, the worker
image is built only when its inputs change, and `main` is not tested again when
the pull request passed with exactly the same content. A new input of the
container job must be added to that script.

Adding a new phase: extend the test matrix here only if the phase introduces
a new tooling requirement (Node for F1, Docker for F4).
