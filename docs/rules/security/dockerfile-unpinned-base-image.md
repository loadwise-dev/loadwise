---
id: dockerfile-unpinned-base-image
title: dockerfile-unpinned-base-image
description: "A Dockerfile uses a base image reference that can change between builds."
checker: security
group: "Rules"
impact: low
fixable: manual
---

## What it flags

A `FROM` image has no tag or uses `:latest`. A version tag is fine; a digest is best.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-unpinned-base-image": "off" }
}
```
