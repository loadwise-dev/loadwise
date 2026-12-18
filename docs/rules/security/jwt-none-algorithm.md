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

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jwt-none-algorithm": "off" }
}
```
