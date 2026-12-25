---
id: java-string-concat-in-loop
title: java-string-concat-in-loop
description: "String concatenation in a Java loop allocates repeatedly; use StringBuilder."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

String concatenation in a Java loop allocates repeatedly; use StringBuilder.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

Repeated `+=` string concatenation inside a Java loop instead of `StringBuilder`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "java-string-concat-in-loop": "off" }
}
```
