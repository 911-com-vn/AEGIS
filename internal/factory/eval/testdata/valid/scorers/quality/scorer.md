---
name: Code Quality
description: Judge diff merge readiness
stages:
  - implement
output: classification
labels:
  - value: clean
    score: 1.0
    description: Merge ready with tests
  - value: needs_work
    score: 0.5
  - value: block
    score: 0.0
passingScore: 0.8
samplingRate: 100
x-aegis:
  judge:
    provider: anthropic
    model: claude-haiku-4-5
    route: judge-default
  budget:
    maxUsdPerTask: 0.40
---
Evaluate whether the implementation diff is merge-ready, follows repository conventions, and includes test evidence.
