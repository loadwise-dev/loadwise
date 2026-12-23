---
id: duplicate-key-read
title: duplicate-key-read
description: "A trace repeats the same key or row read under one parent span."
checker: performance
group: "Trace checks in other languages and databases"
impact: medium
fixable: manual
---

## What it flags

Two or more reads with the same observable lookup, database target and recorded scalar context under one parent. The comparison accepts application-defined context keys. Supported evidence includes a concrete Redis `GET` key or a narrow SQL equality lookup with its bound parameter. Masked targets, ambiguous context, observed writes, transactions or failed calls suppress the suggestion where identity or freshness is uncertain.

## Configuration

`loadwise perf traces <file>` checks for duplicate reads separately from the groups controlled by `--threshold`. The `rules` setting in `loadwise.config.json` does not apply to trace reports.
