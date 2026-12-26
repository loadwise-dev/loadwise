---
id: migration-volatile-default
title: migration-volatile-default
description: "A column is added with a volatile default, which rewrites the table."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-not-null-without-default]
---

## What it flags

Adding a column to an existing PostgreSQL table as `SERIAL` (including `SMALLSERIAL` and `BIGSERIAL`), as an identity or stored generated column, or with a default expression containing a function the checker treats as volatile. These additions can rewrite the table under an exclusive lock. The rule skips tables created earlier in the same migration unit and tables truncated earlier under a transaction in that unit. For default expressions, it skips constants, calls to known non-volatile functions such as `now()` when no other call is considered volatile, and expressions with unresolved placeholders.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-volatile-default`. The migration command does not read `loadwise.config.json`.
