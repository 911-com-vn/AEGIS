# AEGISOrphanRateHigh

## What it means

`aegis_run_orphan_rate` (spec §22.1 #12), the share of runs that ended
orphaned in the last 30 minutes, is above 5% for 10 minutes. With few runs one
orphan is enough to cross it.
An orphan run is one whose node-daemon lost the heartbeat (3 missed)
before the run completed. High orphan rate means nodes are dying
faster than runs finish.

## First 3 things to check

1. **Cluster health** — check `aegis_node_active_ratio` companion
   panel; a low active ratio (nodes standby too often) co-occurs with
   orphan spikes.
2. **Per-node failure log** — `kubectl describe node` (or the cluster
   provider console). Common causes: OOM kill (look for `OOMKilled`
   status), disk full (artifact upload fails), network partition.
3. **Recent container / image pushes** — `git log --since="6 hours
   ago" -- node-daemon/`. New container flags (§11.2) or runtime
   args can crash on boot.

## How to mitigate

1. If single-node: drain the node with
   `aegis-cli node drain <node_id>`. Runs on it transition to
   `run.orphaned` and another node picks up via fair-share.
2. If widespread: escalate (see below).

## How to page

Page **platform** (`#aegis-platform`). Sustained orphan rate means
the Execution Plane is degraded; SLA risk after 30m. Page within
the alert's `for=10m` window, not after.
