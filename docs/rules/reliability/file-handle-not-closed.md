---
id: file-handle-not-closed
title: file-handle-not-closed
description: "A FileHandle from fs/promises open() is not closed on every path, leaking a file descriptor."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

A `FileHandle` from `fs/promises` `open()` is not closed in `finally`, so an error before `close()` leaks the file descriptor. Handles that are returned, stored, passed on or turned into a stream are accepted. A handle closed only in a `catch` block gets its own message, because the success path never closes it.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Confirm nothing else closes it, then close it in `finally` or use `await using`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "file-handle-not-closed": "off" }
}
```
