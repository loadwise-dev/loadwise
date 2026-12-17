---
id: sql-select-star-in-query
title: sql-select-star-in-query
description: "A raw SQL query or a Knex or Kysely query builder selects every column instead of the columns it needs."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A query that selects every column instead of the columns it needs:

- raw SQL with a top-level `SELECT *` passed to `pg`, `mysql2`, Knex `raw` or Prisma `$queryRawUnsafe`;
- a Knex chain with `.select('*')`, `.columns('*')`, `.distinct('*')`, `.first('*')` or `.select()` without arguments;
- an awaited or `.then()`-chained Knex read, such as `await knex('users').where(...)` or `.first()`, that never calls `select`, `columns`, `pluck` or `first` with columns, so Knex sends `SELECT *`;
- a Knex chain whose projection is cleared with `.clearSelect()` or `.clear('select')`/`.clear('columns')` and not narrowed by a later column list;
- a Kysely `.selectAll()` or `.selectAll('table')` on a `selectFrom` chain.

The chain must start at a client the analysis recognises: a typed `Knex`, `Transaction` or `Kysely` value, or one built from an import of `knex` or `kysely`. Knex writes, counts and other aggregates, `pluck`, subqueries passed to another call and chains aliased with `.as()` stay quiet. An explicit `select('*')` or `selectAll()` is reported where it is written, even when the chain has other steps such as `.transacting()` or runs later from a variable, and a builder that is never executed or consumed stays quiet. A Knex read that never picks columns is reported only when it is awaited or chained with `.then()` and every step is a plain filter, join, ordering or paging step. A cleared projection that a later step narrows with a column list stays quiet, and a `.clear()` target that is a mutable binding is not read as its initial value. A single-row read (`.first()`, `executeTakeFirst()`, or SQL with `LIMIT 1` or a `WHERE id =` filter) is reported as contextual.

Projection changes are read in order. After `clearSelect()` or Knex `clear('select')` or `clear('columns')`, selections from before that step no longer count. A Knex clear of `where`, `join`, `order`, `limit` or `offset` preserves the projection. Knex reads with no remaining column selection default to `SELECT *`. A Kysely query needs an explicit `selectAll()` after a clear to match this rule.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

List the columns the caller uses, such as `.select('id', 'total')` or `.select(['id', 'total'])` in Kysely. Keep `*` when the code really needs every column, for example to copy whole rows.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sql-select-star-in-query": "off" }
}
```
