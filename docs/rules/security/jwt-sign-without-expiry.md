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

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-sign-without-expiry": "off" }
}
```
