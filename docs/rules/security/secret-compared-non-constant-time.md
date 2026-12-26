---
id: secret-compared-non-constant-time
title: secret-compared-non-constant-time
description: "A secret is compared with an operation that can vary in timing with its contents."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

An HMAC or hash digest, or a value named like a signature, secret, token, OTP, password or CSRF token, is compared directly with request input. For strict comparisons of two proven strings in a Node module, the fix uses `crypto.timingSafeEqual` and preserves JavaScript string equality.

A yes/no flag that only carries such a name is not reported: an operand typed `boolean`, or a member the same file declares as `boolean` or `z.boolean()`, or writes as `true` or `false` in an object that holds other data.

This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-compared-non-constant-time": "off" }
}
```
