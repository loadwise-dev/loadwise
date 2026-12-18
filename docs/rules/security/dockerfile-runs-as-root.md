---
id: dockerfile-runs-as-root
title: dockerfile-runs-as-root
description: "The final image selects root or inherits an unverified base-image user."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

The final stage has no `USER` instruction, or its last `USER` is root. Builder stages are not checked.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-runs-as-root": "off" }
}
```
