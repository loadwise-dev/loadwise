---
id: unbounded-promise-all
title: unbounded-promise-all
description: "An unbounded Promise.all batch can overload downstream services or retain too many promises even when a queue limits active work."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

Mapping an uncapped list to asynchronous tasks can start too much work at once. Discarding `Promise.all(...)` also lets the function finish before those tasks settle. Awaiting the batch lets the caller observe failures, but it does not limit concurrency. Bound the work before starting it.

`Promise.allSettled` also waits for the whole batch. For mapped work, Loadwise checks for a promise-returning task and an unbounded source both inline and through a single-use local constant.

For `Promise.all(items.map(...))`, Loadwise looks for an external source such as `req.body.ids`, `request.json()`, or the result of `findMany`, `find` or `readdir`. It follows steps such as `filter`, `map` and `split`. A plain function parameter such as `urls` stays quiet in this inline form. With `Promise.all(pending)`, an array built first and passed by name can be reported even when its source is unknown.

Maps that run a database read such as `findUnique` or `query` are left out. The rule recognizes common concurrency limits, including configured `p-limit` and `p-queue` calls in a mapper, and skips recognized chunking loops. Slice the input into batches **before** calling `.map()`. Slicing the resulting promise array leaves every task already started.

A queue can limit active work while a loop keeps appending promises to an array. If the loop submits every item before calling `Promise.all(jobs)`, the array can retain a pending promise per item. Process bounded batches or wait for queue capacity before submitting more work.

An `async-sema` gate can limit active work while an eager map still creates one promise per item. When the rule can verify that the callback acquires a shared semaphore before starting work and releases it afterward, the warning describes the remaining allocation risk.

The rule skips an unchanged local result when the awaited helper returns only scalar values or when a local helper builds the result only from already-awaited batches.

A fresh local promise array also stays quiet when only fixed, non-spread `push` statements can reach it and their conservative total stays within the existing small-list limit. Escapes and appends in loops or callbacks keep the warning.

For a local batch created with `Array.from({ length: count }, worker)`, a small literal count or a small upper bound from `Math.min` limits the number of promises. A worker loop whose count is capped by a function parameter still warrants checking the values passed by callers. A minimum count from `Math.max` alone leaves the batch unbounded.

Check whether the collection is fixed by configuration. A short imported list of literal keys or a collection injected by NestJS can appear with `--all-findings`. Verify its runtime size before relying on that classification.

A finding can carry `confidence: "confirmed"` when a mapper starts asynchronous work for every row in an uncapped database result or request collection. Returning `Promise.resolve` alone does not qualify. The default check requires a discarded `Promise.all` and a Prisma update keyed to each row. Use `--all-findings` to review batches that the caller awaits.

This rule is hidden by default except when Loadwise confirms the following behavior. An uncapped database result feeds an async map, and this function starts the whole batch without waiting for it. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-promise-all": "off" }
}
```
