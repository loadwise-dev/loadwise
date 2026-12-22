---
section: Changed
---

- More findings carry analyzer confidence `confirmed`: `auth-route-without-rate-limit` when the handler verifies the submitted credentials, `unbounded-promise-all` when database rows or request input fan out to async work per item, and `node-sync-fs-in-async` when the call graph shows the call runs per request. Text output adds a `Confirmed:` line, JSON keeps `confidence` and `confidenceReason`, and SARIF results carry `properties.confidence`. Confidence does not change default visibility: all three rules are hidden by the strict default (see the review-first change), so these findings appear with `--all-findings`, first in `loadwise agent triage --include-review-first`, or by default once the rule is set to `"warn"` or `"error"` or `"showUnprovenRules"` is on.
- `express-cookie-auth-missing-csrf` no longer reports a session identity check behind the `bearer` strategy, or behind `passport.authenticate(strategy, { session: false })` when the project's passport-jwt extraction reads only headers, and marks an Express or Fastify finding contextual unless cookie or session middleware is recognized for the route. The rule itself is hidden by the strict default.
