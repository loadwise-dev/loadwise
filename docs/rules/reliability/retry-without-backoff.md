---
id: retry-without-backoff
title: retry-without-backoff
description: "A retry loop calls the network again with no delay between attempts."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

A network call is retried in a loop, or axios-retry is set up, with no wait between attempts.

A loop counts as a retry loop when it is `for (;;)` or `while (true)`, or its condition uses a name such as `attempt` or `retries`. A plain `for (let i = 0; i < 3; i++)` is not checked.

It also flags job queue retry options that retry immediately:

- BullMQ and bull `queue.add(..., { attempts: N })` with N of 2 or more and no `backoff`. When the queue's `new Queue(...)` initialises a `const` or `readonly` binding and its `defaultJobOptions` set `backoff`, nothing is reported; when the construction is not visible or the binding may be reassigned, the finding is contextual.
- bee-queue `queue.createJob(data).retries(N).save()` with no `.backoff(...)` in the chain (bee-queue's default strategy is `immediate`). A job kept in a variable is not checked, since its backoff may be set later.
- pg-boss `boss.send(name, data, { retryLimit: N })` with no `retryDelay` and no `retryBackoff: true`. Contextual, because the queue (`createQueue`) or constructor options may supply a delay.

Only literal options are checked: a spread, a dynamic computed key, a non-literal count or `attempts: 1` stays quiet. Quoted keys such as `'backoff'` are read like plain ones. These findings get no automatic fix: the retry-loop fix adds a wait in a catch block, which does not change a job's options. agenda has no built-in job retry, and SQS and kafkajs leave retry timing to the broker or the consumer, so they are not covered.

superagent's own `.retry(count)` on a request such as `superagent.get(url)`, or one made on an agent from `superagent.agent()`, is reported too: superagent resends a failed request at once and has no delay option. `.retry(0)` and a count the rule cannot read stay quiet; a literal count may use numeric separators (`1_000`) or come from a `const`. A retry loop around a static bracket call such as `ky['get'](url)` counts as a network call. got, ky and undici's `RetryAgent` retry with backoff by default, so their built-in retry options are not reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add exponential backoff with jitter. axios-retry without `retryDelay` is contextual. For a queue, set `backoff: { type: 'exponential', delay }` (BullMQ, bull), chain `.backoff('exponential', delay)` (bee-queue) or pass `retryBackoff: true` with a `retryDelay` (pg-boss).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "retry-without-backoff": "off" }
}
```
