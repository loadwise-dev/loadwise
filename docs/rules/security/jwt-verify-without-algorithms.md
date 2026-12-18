---
id: jwt-verify-without-algorithms
title: jwt-verify-without-algorithms
description: "JWT verification does not restrict the accepted signing algorithms."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

`jsonwebtoken` `verify` without `algorithms` in a literal options object. Public keys, key files and key-lookup callbacks are default; shared secrets are contextual. The fix pins the algorithm the same key signs with in the file.

It also checks:

- NestJS `JwtService` `verify` and `verifyAsync` on an injected service, when the `JwtModule.register` call of its module is known and sets no `verifyOptions.algorithms`. A `publicKey` makes the finding default; otherwise it is contextual. When the registration cannot be read (`registerAsync`, a global module elsewhere), nothing is reported. These findings have no automatic fix.
- passport-jwt strategies, `new Strategy(options)` or a Nest `super(options)` in a class extending `PassportStrategy(Strategy)`, whose literal options have no `algorithms`. passport-jwt passes them to `jsonwebtoken` `verify`. A `secretOrKeyProvider` or a public `secretOrKey` is default; a shared secret is contextual.

jose and fast-jwt are not checked: jose rejects `none` and checks that the key type fits the algorithm, and fast-jwt infers the allowed algorithms from the key.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-verify-without-algorithms": "off" }
}
```
