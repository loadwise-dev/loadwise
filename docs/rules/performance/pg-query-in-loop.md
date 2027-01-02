---
id: pg-query-in-loop
title: pg-query-in-loop
description: "A pg query runs once per loop iteration."
checker: performance
group: "Source checks"
impact: high
fixable: inline
related: [prisma-query-in-loop]
---

## What it flags

Loadwise flags repeated node-postgres `query()` calls. For postgres.js, it checks directly awaited tagged `SELECT` queries with a single equality filter that uses the loop item or one of its fields. The tagged query check skips batch reads, locks and unexecuted query fragments.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider a parameterized set query, relation load or bulk write if ordering and transaction behavior permit it.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-query-in-loop": "off" }
}
```
