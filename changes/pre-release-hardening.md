---
section: Fixed
---

- Keep workspace selections consistent across checks and baseline writes. Validate explicit settings even when the staged selection is empty.
- Preserve paths in binary Git diffs, refresh watch results when an external schema changes, and stop unresponsive scan workers on shutdown.
- Improve PostgreSQL schema comparisons, JSX attribute detection and PHP parsing. Index advice now reflects whether the measured query actually improved.
- Align editor actions with the selected lines and accept standalone checker fix reports in `agent verify --checker`.
