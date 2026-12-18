---
id: angular-subscribe-without-cleanup
title: angular-subscribe-without-cleanup
description: "An RxJS subscription in a component has no completing operator or ngOnDestroy unsubscribe and keeps running after destruction."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

An RxJS subscription in a component has no completing operator or ngOnDestroy unsubscribe and keeps running after destruction.

Put `takeUntilDestroyed()` after operators such as `switchMap()` that create inner subscriptions. An active inner subscription may outlive completion of the outer observable. Operators that wait for their source to complete, such as `last()` and `takeLast()`, do not end an infinite source.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-subscribe-without-cleanup": "off" }
}
```
