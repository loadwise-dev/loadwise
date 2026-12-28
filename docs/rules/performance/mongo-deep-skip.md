---
id: mongo-deep-skip
title: mongo-deep-skip
description: "A MongoDB query skips past many documents to return a page."
checker: performance
group: "Executed query plans"
impact: high
fixable: manual
related: [pg-deep-offset]
---

## What it flags

At least ten times as many entries walked as returned and at least 10,000 skipped per execution. For sequential pages, keyset pagination needs a stable ordering with a unique tie-breaker.

## Configuration

`loadwise perf plan <file>` checks an exported query plan. The `rules` setting in `loadwise.config.json` does not apply to plan reports.
