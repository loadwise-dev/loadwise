---
id: go-defer-before-error-check
title: go-defer-before-error-check
description: "A Go defer closes a resource before its error is checked, so a failed open dereferences nil."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

`defer resp.Body.Close()`, or `defer rows.Close()` after `Query`/`QueryContext`, runs before the call's error result is checked, whatever the error variable is named, so a failed call defers `Close` on a nil value and panics. `os.Open` files are accepted, since `Close` on a nil `*os.File` returns an error instead.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "go-defer-before-error-check": "off" }
}
```
