---
id: mysql-session-on-pool
title: mysql-session-on-pool
description: "A MySQL transaction statement or session lock is sent through a pool, so it lands on a connection other callers reuse."
checker: reliability
group: "Source rules"
impact: critical
fixable: none
related: [pg-transaction-on-pool, pg-advisory-lock-session]
---

## What it flags

A single fixed statement sent through `pool.query()` or `pool.execute()` on a mysql2 pool (callback or promise API) or a `mysql` pool when the statement belongs to one connection's session:

- transaction control: `BEGIN`, `START TRANSACTION`, `COMMIT`, `ROLLBACK` and session `SET autocommit` assignments with either `=` or `:=`, including the string values `'ON'` and `'OFF'`;
- a named lock: `SELECT GET_LOCK(...)`;
- a table lock: `LOCK TABLES`.

Each pool query borrows any idle connection and returns it as soon as the statement finishes. The transaction or lock stays on that connection, the next caller that borrows it inherits it, and the statement meant to end it can run on a different connection.

A batch sent as one query (`BEGIN; ...; COMMIT`) runs on one connection and is not reported, nor is the same statement on a connection from `pool.getConnection()`. Statement text built at runtime is not checked. Knex `raw('BEGIN')` and TypeORM `dataSource.query('BEGIN')` have the same problem but are not checked, because the dialect is only known at runtime.

The checker interprets separators and ordinary comments outside quoted SQL text. If backslash escaping leaves an unterminated quote, it also tries the `NO_BACKSLASH_ESCAPES` interpretation. The checker skips multiple statements and executable comments embedded in a larger statement.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check out one connection with `pool.getConnection()`, run every statement of the transaction or lock on it, and release it in `finally`. Roll back or release the lock before the connection goes back to the pool, and destroy it if that cleanup fails.

The checker recognizes single-quoted and double-quoted autocommit values under ordinary MySQL quoting, and single-quoted values with a character-set introducer. Double quotes are identifiers under ANSI_QUOTES. Adjacent string literals are considered together even with ordinary comments between them. A standalone executable comment can contain the session statement. The driver type does not tell the checker whether the server meets a comment version threshold. When backslash handling could change whether the SQL is one statement or a batch, the query stays out of this single-statement check because the pool type does not establish the active SQL mode.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mysql-session-on-pool": "off" }
}
```
