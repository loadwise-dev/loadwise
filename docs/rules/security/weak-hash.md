---
id: weak-hash
title: weak-hash
description: "A request credential is hashed with MD5 or SHA-1."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A session token, `Authorization` header, API key or other request credential hashed with MD5 or SHA-1: `crypto.createHash('md5' | 'sha1')` (including a stream piped into it) or `crypto.subtle.digest('SHA-1', ...)`, for example `createHash('md5').update(req.cookies.session_token)`. Collisions for both algorithms are practical to compute, so a digest that stands for a credential is not a safe identifier (CWE-328).

The value must come from a request that Loadwise follows from a recognized route handler, either in the handler itself or in a local helper the handler passes it to. The same call in a function that no handler reaches is not reported.

Flagged:

```typescript
app.get('/me', (req, res) => {
  const sessionKey = createHash('md5').update(req.cookies.session_token).digest('hex');
  res.json({ sessionKey });
});
```

Not flagged:

```typescript
app.get('/me', (req, res) => {
  const sessionKey = createHash('sha256').update(req.cookies.session_token).digest('hex');
  res.json({ sessionKey });
});
```

Checksums, ETags and cache keys stay quiet: hashing other request data, or storing the digest under a name such as `cacheKey` or `etag`, is not reported. Pagination cursors and anti-forgery tokens are not credentials. Passwords are reported by [`weak-password-hash`](./weak-password-hash.md), and HMACs are not reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use SHA-256 or stronger. When the digest is stored to look a credential up later, use HMAC-SHA-256 with a server-side key.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "weak-hash": "off" }
}
```
