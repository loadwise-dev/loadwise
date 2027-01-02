---
id: node-sync-fs-in-async
title: node-sync-fs-in-async
description: "A synchronous fs call blocks the event loop inside an async function."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
related: [node-sync-crypto-in-async, node-sync-process-in-async, node-sync-compression-in-async]
---

## What it flags

A synchronous file system call, such as `readFileSync`, inside an async function. It blocks all other requests until it finishes.

A finding is marked `confidence: "confirmed"` when the call runs inside a request handler or within three calls of one, so it blocks the event loop on requests. Startup, script and test paths are not confirmed. Confirmation alone does not set visibility: apart from the case below, a confirmed finding stays hidden with the rule and is listed first once you include the rule's findings.

This rule is hidden by default except when Loadwise confirms the following behavior. A request handler moves file contents synchronously, either itself or in a helper on its call path. Loadwise also flags a handler that calls `statSync` before streaming from the same path at an offset derived from the HTTP Range header. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-sync-fs-in-async": "off" }
}
```
