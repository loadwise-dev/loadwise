---
id: jwt-none-algorithm
title: jwt-none-algorithm
description: "JWT signing or verification allows an unsigned token."
checker: security
group: "Rules"
impact: critical
fixable: inline
---

## What it flags

The `none` algorithm appears in an `algorithms` list, a `sign` call or a fast-jwt `createSigner` call, so unsigned tokens are accepted or produced. jose `new UnsecuredJWT(...).encode()` and `UnsecuredJWT.decode(token)` are reported too, except in client code.

Flagged:

```typescript
jwt.verify(token, key, { algorithms: ['HS256', 'none'] });
```

Not flagged:

```typescript
jwt.verify(token, key, { algorithms: ['HS256'] });
```

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-none-algorithm": "off" }
}
```
