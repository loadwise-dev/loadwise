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

Starting one asynchronous task per item of a list with no size limit, then awaiting `Promise.all`, can start too much work at once.

`Promise.allSettled` also waits for the whole batch. For mapped work, Loadwise checks for a promise-returning task and an unbounded source both inline and through a single-use local constant.

When the list is built inside the call, as in `Promise.all(items.map(...))`, it is reported only if `items` comes from outside data: a variable named `req` or `request` (such as `req.body.ids`), `request.json()`, or the result of `findMany`, `find` or `readdir`, also after steps such as `filter`, `map` or `split`. A plain function parameter such as `urls` is not reported there. An array built first and then passed by name is reported unless Loadwise can see that it is small. Maps that run a database read such as `findUnique` or `query` are left out. The rule recognizes common concurrency limits, including configured `p-limit` and `p-queue` calls in a mapper, and skips recognized chunking loops.

A queue can limit active work while a loop keeps appending promises to an array. If the loop submits every item before calling `Promise.all(jobs)`, the array can retain a pending promise per item. Process bounded batches or wait for queue capacity before submitting more work.

An `async-sema` gate can limit active work while an eager map still creates one promise per item. When the rule can verify that the callback acquires a shared semaphore before starting work and releases it afterward, the warning describes the remaining allocation risk.

The rule skips an unchanged local result when the awaited helper returns only scalar values or when a local helper builds the result only from already-awaited batches.

A fresh local promise array also stays quiet when only fixed, non-spread `push` statements can reach it and their conservative total stays within the existing small-list limit. Escapes and appends in loops or callbacks keep the warning.

For a local batch created with `Array.from({ length: count }, worker)`, a small literal count or a small upper bound from `Math.min` limits the number of promises. A worker loop whose count is capped by a function parameter still warrants checking the values passed by callers. A minimum count from `Math.max` alone leaves the batch unbounded.

Check whether the collection is fixed by configuration. A short imported list of literal keys or a collection injected by NestJS can appear with `--all-findings`. Verify its runtime size before relying on that classification.

A finding is marked `confidence: "confirmed"` when the input maps database rows or request input that nothing limits, and the type of each mapped item is a promise or other thenable produced by a call that does work, not `Promise.resolve`. Confirmation sets review priority, not visibility: while the rule is hidden by default, a confirmed finding stays hidden too and is listed first once you include the rule's findings.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-promise-all": "off" }
}
```
