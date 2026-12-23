---
id: mongo-disk-sort
title: mongo-disk-sort
description: "A MongoDB sort spilled to disk."
checker: performance
group: "Executed query plans"
impact: medium
fixable: manual
related: [pg-disk-sort]
---

## What it flags

A MongoDB sort with at least 1 MiB of reported spill bytes or spill storage, or at least eight spills.

## How to review or fix

Check whether earlier filtering or an index can reduce sorting work.

## Configuration

`loadwise perf plan <file>` checks an exported query plan. The `rules` setting in `loadwise.config.json` does not apply to plan reports.
