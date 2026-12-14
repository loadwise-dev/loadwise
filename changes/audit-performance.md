---
section: Fixed
---

Performance checks account for query shape, index coverage and binding identity. Suggested edits preserve evaluation order and skip unsafe rewrites. MongoDB scans now stop with an upgrade hint if the results require another batch and the driver lacks `runCursorCommand`.
