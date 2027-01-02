---
id: jwt-sign-without-expiry
title: jwt-sign-without-expiry
description: "A signed JWT has no explicit expiration."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

`jsonwebtoken` `sign` with a literal payload and no `expiresIn` option or `exp` claim. Literal NestJS JwtService signing also uses expiry set by its bound JwtModule registration. Unresolved defaults are contextual.

It also checks:

- jose `new SignJWT(payload)....sign(key)` written as one chain with no `.setExpirationTime(...)` link and no `exp` in the payload. A builder kept in a variable is skipped, since another statement may set the expiry. A payload that is not an object literal is contextual.
- fast-jwt `createSigner(options)` with no `expiresIn`, when the signer is called inline or bound to an unexported `const` and every call passes an object literal without `exp`.

These findings have no automatic fix. passport-jwt only verifies, so it has nothing to report here.

By default only one proven form shows: a `jsonwebtoken` or NestJS signing whose object payload names a person or account (`sub`, `email`, `userId`, or an `id` read from a user), with no sign that the missing expiry is a choice. An optional `expiresIn`, a claim such as `jti` or `expiresAt`, a token the code stores, and a refresh, API or unsubscribe token are not proven. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. The payload names a person or account and the token is signed with no `exp` claim or `expiresIn` option, so a copy of it never expires on its own. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-sign-without-expiry": "off" }
}
```
