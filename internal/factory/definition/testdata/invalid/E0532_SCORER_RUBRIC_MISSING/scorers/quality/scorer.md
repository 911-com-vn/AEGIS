---
name: Code Quality
description: Scores the quality of a change.
workers:
  - foreman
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
