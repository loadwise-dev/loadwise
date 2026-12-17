---
id: jwt-weak-secret-literal
title: jwt-weak-secret-literal
description: "JWT signing or verification uses a short (< 32 chars) or weak literal secret susceptible to brute-force forgery."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

JWT signing or verification uses a short (\< 32 chars) or weak literal secret susceptible to brute-force forgery.

Only calls that resolve to a supported JWT library are checked: `jsonwebtoken`, `jose`, `@nestjs/jwt`, `hono/jwt`, fast-jwt (`key` in `createSigner` and `createVerifier` options) and passport-jwt (`secretOrKey` in `new Strategy(options)` or a Nest `super(options)`; skipped with `secretOrKeyProvider`). Local `sign` or `verify` helpers with the same names are not reported. For NestJS `JwtService` calls, only `secret` in the options argument is checked, so a string payload is not treated as the key, and options with a spread or computed key are skipped.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-weak-secret-literal": "off" }
}
```
