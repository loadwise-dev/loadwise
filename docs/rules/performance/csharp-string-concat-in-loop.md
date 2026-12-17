---
id: csharp-string-concat-in-loop
title: csharp-string-concat-in-loop
description: "String concatenation in a C# loop allocates repeatedly; use StringBuilder."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

String concatenation in a C# loop allocates repeatedly; use StringBuilder.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

Repeated `+=` string concatenation inside a C# loop instead of `StringBuilder`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "csharp-string-concat-in-loop": "off" }
}
```
