---
section: Added
---

- The Node `scan()` API accepts `minImpact`, `ignore`, `skip`, `baseline`, `online` and an `AbortSignal`, and reports the checkers that did not complete in `incompleteCheckers`.
- Aborting `scan()` through its signal stops the scan process and the checkers it started, and `scan()` returns without finishing any work in the background.
