---
id: rust-fixed-regex-in-loop
title: rust-fixed-regex-in-loop
description: "A Rust Regex with a fixed pattern is compiled inside a loop."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A Rust Regex with a fixed pattern is compiled inside a loop.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

`Regex::new("pattern")`

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "rust-fixed-regex-in-loop": "off" }
}
```
