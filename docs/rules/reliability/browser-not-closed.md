---
id: browser-not-closed
title: browser-not-closed
description: "A Playwright or Puppeteer browser is not closed in a finally block, so an error leaves the process running."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

A Playwright or Puppeteer browser is launched without a `close()` (or `disconnect()` for `puppeteer.connect`) in `finally`, so a failed run leaves the browser process running. Playwright test files, whose fixtures close the browser, are skipped. A browser closed only in a `catch` block gets its own message, because the success path never closes it.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "browser-not-closed": "off" }
}
```
