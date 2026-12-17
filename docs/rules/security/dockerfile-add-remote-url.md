---
id: dockerfile-add-remote-url
title: dockerfile-add-remote-url
description: "A Dockerfile ADD instruction retrieves a resource from a remote URL."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

`ADD` fetches an `http(s)` URL without a checksum. Download with curl and verify a checksum, or `COPY` a local file.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-add-remote-url": "off" }
}
```
