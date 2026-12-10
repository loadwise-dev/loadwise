---
section: Fixed
---

Security rule `express-cookie-auth-missing-csrf` no longer treats every project middleware mounted before a router as a possible CSRF check. A logger factory, an access guard or a page handler that never reads request headers, body, query or cookies keeps the finding at the default level.
