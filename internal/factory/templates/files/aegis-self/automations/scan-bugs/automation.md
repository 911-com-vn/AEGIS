---
displayName: Scan for bugs
enabled: true
stage: scan
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: scan-bugs
      cron: "23 18 * * 0,1,3,5"
---

Look for bugs: errors that are ignored, resources that are not closed, races, wrong limits, and state that is lost on a restart. Prefer code that changed in the last two weeks.
