---
id: insecure-random-for-secret
title: insecure-random-for-secret
description: "A sensitive token or secret uses a non-cryptographic random source."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

`Math.random()` feeds a token, code, nonce, session or secret, such as `const resetToken = Math.random().toString(36).slice(2)`. A `Math.random()` test that only picks between two fixed literals for a secret, such as `Math.random() < 0.5 ? 'alpha' : 'beta'`, is contextual.

Predictable id generators are flagged only when their value lands in a token, code or secret name, since generating plain ids is what they are for:

- `nanoid()` and `customAlphabet(...)` generators from `nanoid/non-secure`, which draw from `Math.random()`. The main `nanoid` entry is secure and not flagged.
- `shortid()` and `shortid.generate()`: the id is a timestamp and counter with little randomness.

Aliases such as `const makeId = nanoid` or `const generate = shortid.generate`, and `let` generators never reassigned, count too. A plain `code` name is not treated as a secret for these generators, since short URL and reference codes are their most common use.

Not checked: `@faker-js/faker` and `chance` values, which belong in tests and seed data; a secret-named value from them in production code is rare enough that a name match would mostly find fixtures.

By default only a finding marked `confidence: "confirmed"` shows: the name ends in a password, one-time or verification code, reset, login or registration PIN, PKCE code verifier, API key, client secret, coupon code, or a reset, invitation, access, refresh, auth or CSRF token. Names such as `token`, `secret`, `nonce`, `session`, `coupon`, `pin` or `passwordLength` do not confirm. Neither does a value picked from a list (`samples[index]`), test, mock, demo, seed or placeholder data, or the fallback for a missing `crypto` API. A finding with other context, such as test code or a script, stays hidden. The rest of this rule's findings are hidden by default too: they appear with `--all-findings` and in `loadwise agent triage --include-review-first`. Set the rule to `"warn"` or `"error"` under `rules` in the Loadwise config to show all of them. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. A generator that is not cryptographically secure builds a value named as a password, PIN, one-time or verification code, PKCE verifier, API key, client secret, coupon code, or a reset, invitation, access, refresh, auth or CSRF token. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `crypto.randomBytes`, `randomInt` or `randomUUID`; names that only end in `id` are contextual. `Math.floor(Math.random() * N)` has a source fix.

## Example from the editor

```typescript
import { randomBytes, randomInt } from 'node:crypto';
const resetToken = randomBytes(32).toString('hex');
const otp = randomInt(100000, 1000000);
```

Use crypto.randomBytes for tokens, crypto.randomInt for numeric codes and crypto.randomUUID for identifiers.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "insecure-random-for-secret": "off" }
}
```
