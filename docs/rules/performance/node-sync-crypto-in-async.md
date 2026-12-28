---
id: node-sync-crypto-in-async
title: node-sync-crypto-in-async
description: "A synchronous crypto call blocks the event loop inside an async function."
checker: performance
group: "Source checks"
impact: high
fixable: inline
related: [node-sync-process-in-async, node-sync-fs-in-async, node-sync-compression-in-async]
---

## What it flags

A synchronous `crypto` call, such as `scryptSync` or `pbkdf2Sync`, inside an async function. It blocks all other requests until it finishes. A synchronous `crypto` call in a plain, non-async request handler or route method, such as `(req, res) => ...`, is reported too, because it runs on every request.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-sync-crypto-in-async": "off" }
}
```
