---
section: Fixed
---

`react-missing-cleanup` accepts a cleanup that releases an optional handle behind a guard (`if (timer) clearInterval(timer)`, `if (!timer) return`), a cleanup returned inside a branch that registers several listeners, and `addEventListener`/`removeEventListener` pairs whose `capture` option is the same unchanged variable on both calls. A mount-only `window.addEventListener('load', ...)` is contextual, since the page event fires once.
