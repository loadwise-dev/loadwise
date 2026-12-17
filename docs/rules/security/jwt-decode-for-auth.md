---
id: jwt-decode-for-auth
title: jwt-decode-for-auth
description: "Authentication uses decoded JWT claims without verifying the token signature."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

`decode` (`jsonwebtoken`, `JwtService`, the jwt-decode package), jose `decodeJwt` or a fast-jwt `createDecoder()` decoder has no `verify` on the same token and its result becomes `req.user`, is used in a guard or auth middleware, or filters a query. Other uses are contextual. An expiry check with jwt-decode or `decodeJwt` in client code is not reported.

jose `decodeProtectedHeader` is not checked: it returns only the header, which code reads to pick the verification key. passport-jwt only verifies, so it has nothing to report here.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-decode-for-auth": "off" }
}
```
