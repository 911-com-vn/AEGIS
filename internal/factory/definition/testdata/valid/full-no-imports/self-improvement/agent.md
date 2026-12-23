---
x-aegis:
  engine: claude
  model: demo-model
  profile: readonly
  runnerLabels:
    - linux-standard
  budget:
    maxUsdPerTask: 5.0
---

## Self improvement agent

Review the failed runs, group the recurring causes and propose a small,
reviewable improvement to the factory definition.
