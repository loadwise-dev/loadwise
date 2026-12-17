---
id: compose-hardcoded-secret
title: compose-hardcoded-secret
description: "A Docker Compose service supplies a secret as a literal environment value."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A docker-compose `environment:` entry sets a secret-looking key to a literal value instead of a substitution or secret.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "compose-hardcoded-secret": "off" }
}
```
