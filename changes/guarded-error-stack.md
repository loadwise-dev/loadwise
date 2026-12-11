---
section: Fixed
---

Reliability rule `throw-non-error` now asks for review when a guarded error has an unresolved type and the thrown object explicitly copies its stack. It no longer claims the stack is missing in this case.
