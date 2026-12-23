---
name: Code Quality
description: Scores the quality of a change.
workers:
  - impl
  - reviewer
labels:
  - value: excellent
    score: 0.95
    description: Correct, tested and documented.
  - value: acceptable
    score: 0.6
    description: Works, but needs polish.
  - value: poor
    score: 0.1
    description: Broken or untested.
passingScore: 0.6
samplingRate: 50
x-aegis:
  budget:
    maxUsdPerTask: 5.0
  reasoningLevel: medium
---

## Rubric

Award `excellent` when the change is correct, well tested and documented.
Award `acceptable` when the change works but misses tests or documentation.
Award `poor` when the change is broken, untested or unsafe.
