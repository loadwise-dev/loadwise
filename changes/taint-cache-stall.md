---
section: Fixed
---

Security scans no longer stall on large repositories with long chains of helper functions. A taint result computed from a return summary that is not final was recomputed on every path that reached it, which grows exponentially with the depth of the chain. It is now kept for the one lookup and summary state it was computed under and never settled, so it cannot hide a value or leak into a later lookup. Findings do not change.
