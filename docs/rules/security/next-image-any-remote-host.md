---
id: next-image-any-remote-host
title: next-image-any-remote-host
description: "A Next.js images.remotePatterns entry sets hostname '**', so the image optimizer fetches and serves any host (open proxy)."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A Next.js `images.remotePatterns` entry sets `hostname: '**'`, so the image optimizer fetches and serves images from any host the entry's protocol, port and pathname allow: a proxy anyone can use.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "next-image-any-remote-host": "off" }
}
```
