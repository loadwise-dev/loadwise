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

This rule is hidden by default except when Loadwise confirms the following behavior. The only close call follows an awaited read or write on a local file handle. If that operation rejects, execution skips close and leaves the file descriptor open. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Confirm nothing else closes it, then close it in `finally` or use `await using`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "file-handle-not-closed": "off" }
}
```
