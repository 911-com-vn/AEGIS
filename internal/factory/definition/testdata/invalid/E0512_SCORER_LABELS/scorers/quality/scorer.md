---
name: Code Quality
description: Scores the quality of a change.
workers:
  - foreman
labels:
  - value: excellent
    score: 0.9
  - value: great
    score: 0.95
passingScore: 0.6
x-aegis:
  budget:
    maxUsdPerTask: 5.0
---

## Rubric

Every label scores above passingScore, so no failing label exists.
