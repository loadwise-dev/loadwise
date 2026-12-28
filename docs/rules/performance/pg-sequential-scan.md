---
id: pg-sequential-scan
title: pg-sequential-scan
description: "A PostgreSQL plan scans many rows for each one it returns."
checker: performance
group: "Executed query plans"
impact: high
fixable: manual
related: [mongo-collection-scan]
---

## What it flags

At least 1,000 examined and at least 100 examined per returned record, treating zero returns as one for this ratio.

## How to review or fix

Review selectivity and available indexes. The plan gives rows per loop, so Loadwise multiplies them by the number of loops.

## Configuration

`loadwise perf plan <file>` checks an exported query plan. The `rules` setting in `loadwise.config.json` does not apply to plan reports.
