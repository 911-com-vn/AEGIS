# Runbook: Local SQLite Performance Tuning (`F17-Δ15 #167`)

When running local SQLite caches inside `node-daemon` or sidecar workers:
- `PRAGMA journal_mode = WAL;`
- `PRAGMA busy_timeout = 5000;`
- `PRAGMA synchronous = NORMAL;`
- `PRAGMA mmap_size = 67108864;` (64 MiB)
- Maintain covering indexes on `(session_id, created_at)` for fast tail scans.
