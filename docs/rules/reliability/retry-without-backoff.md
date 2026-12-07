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

superagent's own `.retry(count)` on a request such as `superagent.get(url)` is reported too: superagent resends a failed request at once and has no delay option. `.retry(0)` and a count the rule cannot read stay quiet. got, ky and undici's `RetryAgent` retry with backoff by default, so their built-in retry options are not reported.

## How to review or fix

Add exponential backoff with jitter. axios-retry without `retryDelay` is contextual.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "retry-without-backoff": "off" }
}
```
