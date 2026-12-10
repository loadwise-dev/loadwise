---
section: Fixed
---

Reliability rule `async-promise-executor` no longer reports an executor that forwards every failure to the outer promise: an empty body, or one whose code outside a try whose catch calls `reject` first only calls `resolve` or `reject` with plain values, including inside loops over arrays. An executor that has no unforwarded await or throw, or that arms a settling timer before its first await, is now reported as contextual. Awaiting `setTimeout` from `node:timers/promises` without an abort signal no longer counts as an await that can reject.
