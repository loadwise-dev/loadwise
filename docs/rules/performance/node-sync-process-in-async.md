---
id: node-sync-process-in-async
title: node-sync-process-in-async
description: "A synchronous child_process call blocks the event loop inside an async function."
checker: performance
group: "Source checks"
impact: high
fixable: inline
related: [node-sync-crypto-in-async, node-sync-fs-in-async, node-sync-compression-in-async]
---

## What it flags

A synchronous `child_process` call, such as `execFileSync`, inside an async function. It blocks all other requests until it finishes.

This rule is hidden by default except when Loadwise confirms the following behavior. A synchronous child process blocks Electron's main event loop before a BrowserWindow update is sent to the renderer. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-sync-process-in-async": "off" }
}
```
