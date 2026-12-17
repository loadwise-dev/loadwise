---
id: bcrypt-low-cost
title: bcrypt-low-cost
description: "A bcrypt password hash uses a work factor below the recommended minimum."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

A literal bcrypt cost below the configured minimum (10 by default) passed to `hash`, `hashSync`, `genSalt` or `genSaltSync` from `bcrypt`, `bcryptjs` or `@node-rs/bcrypt` (the `cost` option in `@node-rs/bcrypt` 2, also as a shorthand `{ cost }` of a constant).

argon2, PBKDF2 and scrypt work factors are checked by [`weak-password-hash`](weak-password-hash.md).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use a cost at or above your minimum and measure the hashing time. The work factor is 2 raised to the cost. An inline fix proposes 12 when that meets the configured minimum. For a higher minimum, choose the cost manually.

## Configuration

Set `minCost` in `loadwise.config.json` to an integer from 1 through 31. The default is 10.

```json
{
  "rules": {
    "bcrypt-low-cost": { "level": "warn", "options": { "minCost": 12 } }
  }
}
```

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "bcrypt-low-cost": "off" }
}
```
