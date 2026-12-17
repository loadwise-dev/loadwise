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

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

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
