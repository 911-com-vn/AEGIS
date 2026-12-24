# Release Upgrade Safety — 7-Gate Checklist

> **F17-Δ18 #292** — Adapted from OpenBot `.agents/skills/release-upgrade-safety/SKILL.md`.

Run before cutting any `gatewayd` or `node-daemon` release:

1. **Gate A — SQLite / Migrations (R7):** Never modify shipped migrations (`0005`–`0025`). New DDL goes into an up-only numbered file (`0026+`) and passes `go test ./db/migrations`.
2. **Gate B — On-Disk State:** Verify `data/agent_sessions/` lock, heartbeat, snapshot, and queue JSON formats remain backward-readable when rolling back one version.
3. **Gate C — HTTP / Team API:** Preserve existing response fields on `/api/v1/*`; add only optional fields. Confirm weak ETag `304` responses include `ETag`.
4. **Gate D — Tunnel / IPC:** Keep `daemon.mjs` ↔ `gatewayd` tunnel envelope compatible across mixed versions during rolling restarts.
5. **Gate E — Account / Worker Isolation:** Confirm credentials remain redacted in logs and `GET /api/v1/system/support-bundle`.
6. **Gate F — Updater / Swap Safety:** Swap `gatewayd-new.exe` → `gatewayd.exe` cleanly; never kill healthy running sessions solely due to bundle freshness.
7. **Gate G — Reverse States:** Verify clean downgrade/restart without orphaned lock files or crash loops.
