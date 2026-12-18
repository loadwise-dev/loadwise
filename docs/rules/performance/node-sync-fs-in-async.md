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

A recognized synchronous API blocks an async function. Examples include `readFileSync`, `gzipSync`, `scryptSync` and `execFileSync`.

A finding is marked `confidence: "confirmed"` when the call runs inside a request handler or within three calls of one, so it blocks the event loop on requests. Startup, script and test paths are not confirmed. Confirmation sets review priority, not visibility: while the rule is hidden by default, a confirmed finding stays hidden too and is listed first once you include the rule's findings.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-sync-fs-in-async": "off" }
}
```
