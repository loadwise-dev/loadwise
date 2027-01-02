---
id: node-sync-compression-in-async
title: node-sync-compression-in-async
description: "A synchronous zlib call blocks the event loop inside an async function."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [node-sync-crypto-in-async, node-sync-process-in-async, node-sync-fs-in-async]
---

## What it flags

A synchronous zlib call, such as `gzipSync`, inside an async function. It blocks all other requests until it finishes.

This rule is hidden by default except when Loadwise confirms the following behavior. This request path decompresses an entire fetched response synchronously on the event loop without an explicit output limit. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-sync-compression-in-async": "off" }
}
```
