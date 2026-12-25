---
id: migration-mysql-table-copy
title: migration-mysql-table-copy
description: "A MySQL ALTER copies the whole table."
checker: reliability
group: "Migration safety"
impact: critical
fixable: inline
related: [migration-mysql-lock-unspecified]
---

## What it flags

A MySQL change to an existing table that requests `ALGORITHM=COPY`, modifies a column definition, drops the primary key, or converts the character set. The copy can block writes.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-mysql-table-copy`. The migration command does not read `loadwise.config.json`.
