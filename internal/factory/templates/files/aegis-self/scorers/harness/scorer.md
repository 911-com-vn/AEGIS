---
name: Harness
description: Whether the harness accepted the work of the implementer
workers:
  - implement
output: classification
labels:
  - value: accepted
    score: 1.0
  - value: refused
    score: 0.0
passingScore: 1.0
samplingRate: 100
x-aegis:
  selfImprovement: true
  budget:
    maxUsdPerTask: 0.01
  evaluator:
    mode: deterministic
    rules:
      - type: harness_passed
---
The result of the harness decides; no model is asked.
