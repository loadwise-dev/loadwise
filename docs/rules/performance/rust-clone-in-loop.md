---
id: rust-clone-in-loop
title: rust-clone-in-loop
description: "Cloning values inside a Rust loop adds avoidable heap allocations."
checker: performance
group: "Polyglot source checks"
impact: low
fixable: manual
---

## What it flags

Cloning values inside a Rust loop adds avoidable heap allocations.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

Calling `.clone()` inside a Rust loop adds avoidable heap allocations.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "rust-clone-in-loop": "off" }
}
```
