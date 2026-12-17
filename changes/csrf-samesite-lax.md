---
section: Changed
---

Security rule `express-cookie-auth-missing-csrf` treats a session cookie that visibly sets `SameSite=Lax` as protection against cross-site POST, PUT, PATCH and DELETE requests, so the analyzer marks those findings contextual. `SameSite=None`, an unreadable value and routes with an unknown method keep a non-contextual finding, which shows by default only when the rule is set to `"warn"` or `"error"` or `"showUnprovenRules"` is on, because the strict default hides the rule.
