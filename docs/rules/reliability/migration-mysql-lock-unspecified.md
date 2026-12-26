---
id: migration-mysql-lock-unspecified
title: migration-mysql-lock-unspecified
description: "A MySQL ALTER does not state its LOCK level."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-mysql-table-copy]
---

## What it flags

A MySQL `ALTER TABLE` or `CREATE INDEX` on an existing table lacking both `ALGORITHM=INSTANT` and `LOCK=NONE`. An explicit lock such as `LOCK=SHARED` can still block writes. Detected table copies are reported under `migration-mysql-table-copy`. This rule skips statements that only rename a table.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-mysql-lock-unspecified`. The migration command does not read `loadwise.config.json`.
