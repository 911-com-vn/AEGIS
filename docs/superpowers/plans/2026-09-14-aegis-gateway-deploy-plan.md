# AEGIS Gateway Deploy Plan (HTTP -> Asynq -> dispatch -> SSE)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> to execute this plan in a fresh isolated session. The executor daemon+engine loop is
> ALREADY proven (claude container + deepseek end-to-end, migration 10/10 on pgvector
> PG, healthcheck 5/5, runbook docs/operations/runbook.md). This plan closes the LAST
> unproven segment: the gateway HTTP/queue/SSE FRONT.

## Goal + Definition of Done

Prove, on a real (local, disposable) deployment, that a run dispatched through the
GATEWAY (not a direct NATS publish) flows: HTTP -> Asynq queue -> dispatch worker ->
NATS -> daemon -> engine -> events -> NATS durable consumer -> SSE hub -> a subscribed
client sees stdout + completed. Two engines: deepseek (api) then claude (container).

**Done when:** a client subscribed to SSE sees `completed` for a run created via
`POST /api/v1/runs`, with an `evt_` ULID event_id, on BOTH deepseek and claude; and
`/status` reports gateway up + nats true + redis true + nodes 1.

## Context (grounded facts, verified 2026-09-14)

- Gateway entrypoint: `go run ./cmd/gatewayd` (thin wrapper over `package gateway`).
- Config (internal/config/config.go): `AEGIS_GATEWAY_HTTP_ADDR` (:8443), `AEGIS_NATS_URL`
  (nats://localhost:4222), `AEGIS_REDIS_ADDR` (localhost:6379), `AEGIS_WORKSPACE_MOUNT`,
  `AEGIS_TLS_CERT_FILE/KEY_FILE`, `AEGIS_SHUTDOWN_TIMEOUT`.
- **`AEGIS_PG_DSN`**: single DSN wiring Postgres-backed audit ledger, approval store,
  task budget, run store. **Fail-closed**: set-but-unreachable is FATAL; unset = loud
  warning + everything no-op/in-process. For a meaningful rehearsal, SET it.
- Asynq dispatch worker starts inside gatewayd: reads `dispatch:run` tasks, picks a node,
  publishes to NATS. Disabled with a log if NATS publish setup fails.
- NATS consumer fans `aegis.v1.*.run.>` into the SSE hub via a JetStream durable consumer
  (T2 replay PROVEN by TestNatsConsumerDurableReplayT2).
- Dispatch route `POST /api/v1/runs` behind auth: HMAC + capability token claim
  `agent.admin.console` (internal/auth/identity.go). `/status` also requires Bearer.
- SSE: internal/stream/sse.go ServeSSE (per-run stream, idle timeout).
- Worker image `company/aegis-worker:v2.0` is built and has claude; host claude is
  OAuth-authenticated; staging carries it into the container.

## Environment (disposable)

- NATS with JetStream on 127.0.0.1:4222 (aegis-nats-dev).
- Redis on 127.0.0.1:6380 (aegis-redis-dev2).
- **pgvector PG**: `docker run -d --name aegis-pgv -e POSTGRES_PASSWORD=aegis
  -e POSTGRES_USER=aegis -e POSTGRES_DB=aegis -p 5433:5432 pgvector/pgvector:pg16`.
- Gateway on 127.0.0.1:8443.
- DeepSeek key at /tmp/aegis-deepseek-key (funded).

## File structure

- `/tmp/gw-run.sh` - start/stop gatewayd with env (not committed).
- `/tmp/sse-client.mjs` - Node SSE subscribe client (no deps).
- Repo change: none required unless a gap is found -> follow-up commit in the session.

## Tasks

### Task 1 - Bring up the pgvector PG + run migrations
1. Start the pgvector container; wait for readiness.
2. `DATABASE_URL=postgres://aegis:aegis@127.0.0.1:5433/aegis bash db/migrations/run.sh`
   -> expect `10 applied, 0 already up to date`.
3. Verify: schema_migrations=10; vector extension present.
4. DSN = `postgres://aegis:aegis@127.0.0.1:5433/aegis`.
**Exit gate:** migrations 10/10 on a pgvector PG.

### Task 2 - Config env + healthcheck gate
1. Confirm NATS(4222), Redis(6380), pgvector-PG(5433) reachable.
2. Run `node node-daemon/healthcheck.mjs` with AEGIS_NATS_URL / AEGIS_REDIS_ADDR / AEGIS_PG_DSN
   set -> expect 5/5 PASS. (`AEGIS_REDIS_ADDR` la `host:port`, khong phai URL.)
**Exit gate:** healthcheck all-pass.

### Task 3 - Auth: obtain a Bearer token with agent.admin.console
1. Read internal/auth/identity.go to find the signing key + how to mint a capability token
   with the `agent.admin.console` claim (aegis-cli subcommand, an env secret, or dev key).
2. If no documented mint command, write a tiny throwaway signer using the existing signer.
   Goal: ONE valid Bearer token for the rehearsal, not an auth redesign.
3. Verify `GET /status` returns 200 with the token.
**Exit gate:** a Bearer token accepted by the gateway.

### Task 4 - Start the gateway + verify durable consumer
1. Start gatewayd with AEGIS_PG_DSN / AEGIS_NATS_URL / AEGIS_REDIS_ADDR / AEGIS_GATEWAY_HTTP_ADDR.
2. Verify logs: audit->postgres, approval->postgres, run state->postgres, dispatch worker
   started, durable consumer ready.
3. Verify `nats stream ls` + durable `gateway_run_consumer`.
4. Verify `GET /status` -> gateway up, nats true, redis true.
**Exit gate:** gateway boots with all Postgres stores wired (no no-op warnings) + /status green.

### Task 5 - Start the daemon + an SSE client
1. Start node-daemon (--node-id=node_gw --nats-url=nats://127.0.0.1:4222); confirm nodes=1 on /status.
2. Write /tmp/sse-client.mjs subscribing to the run SSE stream (per internal/stream ServeSSE path).
**Exit gate:** /status nodes=1; SSE client connects.

### Task 6 - HTTP dispatch end-to-end: deepseek then claude
1. `POST /api/v1/runs` (Bearer token + `Idempotency-Key`) body
   `{"engine":"deepseek","prompt":"Reply with exactly: GATEWAY-OK",...}` - capture run_id.
2. SSE client sees stdout events then `completed` (evt_ ULID, exit_code 0).
3. Repeat with `"engine":"claude"` (container) -> SSE sees stdout then `completed`.
4. Verify the run/task tree via an authenticated read endpoint.
**Exit gate:** BOTH engines dispatch through the gateway and complete via SSE.

### Task 7 - T2 replay on the running gateway
1. Publish an event, kill the gateway, restart it.
2. Verify the durable consumer resumes (no events lost across restart).
**Exit gate:** replay verified.

### Task 8 - Runbook update + cleanup + rollback
1. Update docs/operations/runbook.md with the real gateway env block + start command + token note + SSE recipe.
2. Cleanup: stop gateway + daemon; `docker rm -f aegis-pgv`.
3. Record rollback: code revert + migration immutability (R7).
**Exit gate:** runbook reflects the real rehearsal; environment cleaned.
**Commit:** one docs commit.

## Risks / notes
- Task 3 (auth token) is the most likely gap; use a throwaway minter, do NOT redesign auth.
- Use `/admin/api/runs` if that is the only run-listing route. Confirm SSE path in Task 5.
- AEGIS_PG_DSN unset => silent no-op; ALWAYS set it in this rehearsal.
