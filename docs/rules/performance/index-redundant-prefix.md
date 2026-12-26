---
id: index-redundant-prefix
title: index-redundant-prefix
description: "An index repeats the leading columns of a longer index on the same table, adding write cost for no read benefit."
checker: performance
group: "Schema-aware index checks"
impact: low
fixable: inline
---

## What it flags

An index repeats the leading columns of a longer index on the same table (or duplicates it), adding write and memory cost while serving no read the longer one cannot; drop the shorter one (for Sequelize, remove it from the model too, since `sync({ alter: true })` recreates it). An index inherited from a base entity is reported once, at the base class.

When Loadwise recognizes a foreign key index in Django's `sqlmigrate` output, check the `ForeignKey` field in the model. If you confirm the index is redundant, set `db_index=False` on the field and run `makemigrations`. For an index that Django creates on an automatic `ManyToManyField` join table, the finding appears only with `--all-findings`.

When Loadwise pairs a reported Drizzle schema index with the same index in a migration listed in the journal, it shows the migration finding only with `--all-findings`. The match must be unique. Review the schema declaration and generate a new migration for any change.

In a [Prisma 8 contract](/guides/prisma-typeorm-drizzle#schema-checks), an unconditional `@@index` on exactly the relation fields replaces the default relation index. Loadwise counts it once. If a declared index duplicates an existing key, check the emitted contract before editing the source.

Two constraints in one `CREATE TABLE` can share an index. For example, in SQLite, `CREATE TABLE accounts (id INT, UNIQUE (id), PRIMARY KEY (id))` creates a single index. Check `PRAGMA index_list('accounts')` before changing the migration. If the primary key already supplies the only index, removing the duplicate constraint saves no index maintenance.

[PostgreSQL](https://www.postgresql.org/docs/current/sql-createtable.html) discards a redundant `UNIQUE` constraint when the same `CREATE TABLE` declares a primary key on those columns. A separate `CREATE UNIQUE INDEX` statement can still add a second index. A model column that is both primary key and `unique` on PostgreSQL, and an index in a `down.sql` rollback script, are only shown with `--all-findings`.

When reading JavaScript and TypeScript migrations, Loadwise ignores expected SQL in `expect(...).toMatchInlineSnapshot(...)` literals. Actual migration statements in the same file still count.

This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-redundant-prefix": "off" }
}
```
