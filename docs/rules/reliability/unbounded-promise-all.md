---
id: unbounded-promise-all
title: unbounded-promise-all
description: "Promise.all runs over an unbounded collection without a concurrency limit, risking memory spikes or downstream saturation."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

`Promise.all` runs over an unbounded collection without a concurrency limit (`p-limit`, `pMap`, `PromisePool`, or chunking).

An `async-sema` gate can limit active work while an eager map still creates one promise per item. When the rule can verify that the callback acquires a shared semaphore before starting work and releases it afterward, the warning describes the remaining allocation risk.

The rule skips an unchanged local result when the awaited helper returns only scalar values or when a local helper builds the result only from already-awaited batches.

A fresh local promise array also stays quiet when only fixed, non-spread `push` statements can reach it and their conservative total stays within the existing small-list limit. Escapes and appends in loops or callbacks keep the warning.

Check whether the collection is fixed by configuration. A short imported list of literal keys or a collection injected by NestJS can appear with `--include-contextual`. Verify its runtime size before relying on that classification.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-promise-all": "off" }
}
```
