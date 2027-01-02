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

By default the rule shows any base image except a Gitpod workspace or one in a path that names local work, tests, benchmarks, demos or examples. The rest appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. The base image reference has no version tag or digest, so the same Dockerfile can build on a different image later. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-unpinned-base-image": "off" }
}
```
