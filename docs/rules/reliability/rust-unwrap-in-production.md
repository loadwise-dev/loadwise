---
id: rust-unwrap-in-production
title: rust-unwrap-in-production
description: "Rust code outside tests calls unwrap(), turning an Err or None into a panic."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

`.unwrap()` in non-test code panics on `None` or `Err`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Test modules, `static`/`const` items and lock guards are accepted. Handle the case or use `expect` with the invariant that makes it safe.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "rust-unwrap-in-production": "off" }
}
```
