---
id: redis-repeated-read
title: redis-repeated-read
description: "A trace shows repeated sibling Redis GET or HGET calls."
checker: performance
group: "Trace checks in other languages and databases"
impact: medium
fixable: manual
---

## What it flags

Repeated sibling `GET` or `HGET` calls.

## How to review or fix

Consider compatible multi-key reads or bounded pipelining with appropriate cluster slots, ordering and error handling. Recognized pipeline children are excluded.

## Configuration

`loadwise perf traces <file>` reports a group from 5 matching calls. Change this with `--threshold <count>` (at least 2). The `rules` setting in `loadwise.config.json` does not apply to trace reports.
