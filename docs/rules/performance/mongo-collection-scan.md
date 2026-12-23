---
id: mongo-collection-scan
title: mongo-collection-scan
description: "A MongoDB plan scans many documents for each one it returns."
checker: performance
group: "Executed query plans"
impact: high
fixable: manual
related: [pg-sequential-scan]
---

## What it flags

At least 1,000 examined and at least 100 examined per returned record, treating zero returns as one for this ratio.

## How to review or fix

Review selectivity and available indexes. PostgreSQL totals use the reported per-loop averages.

## Configuration

`loadwise perf plan <file>` checks an exported query plan. The `rules` setting in `loadwise.config.json` does not apply to plan reports.
