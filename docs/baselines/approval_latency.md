# Baseline: Approval Decision Time

**Why this matters:** Spec §22 metric `aegis.approval.decision_time.p50 < 5m`.
Without baseline, we cannot tell whether AEGIS approval is faster or slower
than the human-in-the-loop processes it replaces.

**When measured:** F5 (first approval flow).

**Target:** p50 < 5 minutes; p95 < 15 minutes.

## Current measurement

Pre-AEGIS baseline (manual approval via Slack/email) to be captured in F5
kickoff spike. Compare to AEGIS numbers after F5 ships.
