---
section: Fixed
---

Performance rules `node-event-listener-leak` and `json-stringify-in-loop` now recognize ref-stored unmount aliases, effect-destroyed fresh nodes, `static readonly` literal lists, request-owned streams torn down via disconnect helpers, pre-throw logger diagnostics, and loop-local variables saved into per-item output records.
