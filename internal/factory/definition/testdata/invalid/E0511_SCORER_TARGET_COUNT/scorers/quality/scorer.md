---
name: Code Quality
description: Scores the quality of a change.
workers:
  - foreman
scopeMode: task
labels:
  - value: excellent
    score: 0.95
  - value: poor
    score: 0.1
passingScore: 0.6
x-aegis:
  budget:
    maxUsdPerTask: 5.0
---

## Rubric

Award `excellent` when the change is correct, tested and documented.
