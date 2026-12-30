---
section: Fixed
---

Queued engine requests retain their original working directory and environment during fallback. Broken pipes now release waiting requests, and waiting again reuses the result without closing a newer session.
