---
id: regex-catastrophic-backtracking
title: regex-catastrophic-backtracking
description: "A regular expression that can backtrack exponentially or in polynomial time runs on request input."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A fixed regular expression with nested or overlapping repetition (such as `(a+)+` or `(a|aa)+`), or overlapping repeats in sequence (such as `\s+.*\s+$`), runs on request input and can backtrack exponentially or in polynomial time, blocking the event loop. Rewrite it so each part matches text one way. Cutting the input to a fixed length first, such as `slice(0, 254)`, clears only the polynomial cases.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "regex-catastrophic-backtracking": "off" }
}
```
