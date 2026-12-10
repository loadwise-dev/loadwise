---
section: Fixed
---

Reliability rule `async-promise-executor` distinguishes discarded rejections that can leave callers pending from contextual cases. It recognizes returned thenables, catches that forward failures and then do more work, and timers that can still settle callers. Awaiting a plain `node:timers/promises` delay is contextual when the delay is numeric, the result is primitive or omitted, and the options cannot abort it.
