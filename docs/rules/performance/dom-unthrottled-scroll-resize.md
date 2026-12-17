---
id: dom-unthrottled-scroll-resize
title: dom-unthrottled-scroll-resize
description: "A scroll, resize, mousemove, wheel or touch listener runs unthrottled work (or is non-passive) on the main thread."
checker: performance
group: "Source checks"
impact: low
fixable: inline
---

## What it flags

A scroll, resize, mousemove, wheel or touch listener runs unthrottled work (or is non-passive) on the main thread.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dom-unthrottled-scroll-resize": "off" }
}
```
