---
id: pg-disk-sort
title: pg-disk-sort
description: "A PostgreSQL sort spilled to disk."
checker: performance
group: "Executed query plans"
impact: medium
fixable: manual
related: [mongo-disk-sort]
---

## What it flags

At least 1,024 KiB of disk use by a PostgreSQL sort participant, including a reported incremental-sort group peak.

## How to review or fix

Check whether earlier filtering or an index can reduce sorting work.

## Configuration

`loadwise perf plan <file>` checks an exported query plan. The `rules` setting in `loadwise.config.json` does not apply to plan reports.
