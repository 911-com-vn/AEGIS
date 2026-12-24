# Runbook: Truth Object Restore (`F17-Δ14 #168`)

1. Stop contending gateways (verify `relay_fences` token monotonicity).
2. Read the latest `non_secret_state_snapshots` row or `data/state_snapshot.json` (`mode 0600`).
3. Run `SweepOrphanedRuns` with a `30m` grace window against active tunnel connections.
4. Restore revoked session/principal cutoffs before reopening `/aegis/v1/tunnel`.
5. Run `GET /healthz` and verify all nodes re-register cleanly.
