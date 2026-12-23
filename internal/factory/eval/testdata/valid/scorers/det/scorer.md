---
name: Deterministic Evidence
scopeMode: task
labels:
  - value: pass
    score: 1.0
  - value: fail
    score: 0.0
passingScore: 1.0
samplingRate: 100
x-aegis:
  evaluator:
    mode: deterministic
    rules:
      - type: required_artifact
        artifact: tests.txt
      - type: regex_match
        pattern: "PASS"
---
Check objective evidence locally with zero LLM tokens.
