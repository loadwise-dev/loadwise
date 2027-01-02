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

Comparisons that authenticate nothing are not reported: one with a fixed string shorter than five characters, such as a `'@me'` placeholder; one inside `filter` that drops equal entries or inside `map` that returns the value for an equal entry; and an `if` in a function that returns the new value on every path and the stored one on some, as a secret rotation does.

A comparison of two values from the same request is not reported either, such as a double-submit CSRF check that compares a cookie with a body field: the caller already holds both. Loadwise has to see both values come from the cookies, headers, query or body, also through a helper that only returns them or a zod schema that only checks them. A signed cookie counts as well: its value is readable next to the signature, so the caller that sent it knows it. A value from the environment, a store or the session, one that was decrypted, the claims of a verified token, and one of unknown origin keep the finding.

This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-compared-non-constant-time": "off" }
}
```
