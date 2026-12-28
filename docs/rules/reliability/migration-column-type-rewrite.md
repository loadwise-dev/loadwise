---
id: migration-column-type-rewrite
title: migration-column-type-rewrite
description: "A migration changes a column type in a way that rewrites the table."
checker: reliability
group: "Migration safety"
impact: critical
fixable: inline
related: [migration-table-rewrite-command]
---

## What it flags

A PostgreSQL column type change that can rewrite the table and rebuild its indexes under an exclusive lock.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-column-type-rewrite`. The migration command does not read `loadwise.config.json`.
