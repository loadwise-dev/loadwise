---
id: pool-without-connection-timeout
title: pool-without-connection-timeout
description: "A pg pool or client, built directly or by TypeORM or Drizzle, sets no connection timeout, so it waits forever."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

A `pg` `Pool` or `Client` is created without `connectionTimeoutMillis`; its default of `0` waits for a connection forever, so an exhausted pool or unreachable database hangs the caller.

Two libraries build that pool from their own options and are checked too:

- TypeORM `new DataSource({ type: 'postgres', ... })` without `connectTimeoutMS` or `extra.connectionTimeoutMillis`;
- Drizzle `drizzle(url)` or `drizzle({ connection })` from `drizzle-orm/node-postgres` whose connection sets no `connectionTimeoutMillis`. `drizzle(pool)` and `drizzle({ client })` reuse a pool that is checked where it is built.

Other drivers are not checked because their defaults already time out: Prisma `pool_timeout`, Sequelize `acquire`, Knex, Objection and MikroORM `acquireConnectionTimeout`, postgres.js `connect_timeout`, MongoDB and Mongoose `serverSelectionTimeoutMS`, ioredis and node-redis. Kysely receives a pg `Pool` that the caller constructs, which is checked there. Options held in a variable or spread may set the timeout, so they are not reported.

MySQL2 uses `connectTimeout` for connection setup. An exhausted MySQL2 pool can wait indefinitely under its default queue settings. This rule covers the PostgreSQL options above. [MySQL2 timeout reference](https://sidorares.github.io/node-mysql2/docs/documentation/timeouts)

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Choose a timeout that fits the caller's connection acquisition budget. A configured timeout can add the option to a literal PostgreSQL config or replace a literal zero. Review the callers' timeout and error handling before applying the edit.

The preview requires a constructor declaration that accepts the configured number, so TypeORM and Drizzle findings have no edit. Review options checked with `satisfies` manually.

## Configuration

Set `connectionTimeoutMillis` to your timeout in milliseconds to enable a review-only edit. The accepted range is 1 to 2,147,483,647, and the option has no default.

Preview the individual edit with `loadwise fix rel --id <id> --dry-run`. Apply it with `loadwise fix rel --id <id>` after review. If the configured timeout changes, scan again for the new ID. In the editor, choose **Review fix** to see the exact timeout and confirm the edit.

```json
{
  "rules": { "pool-without-connection-timeout": { "level": "warn", "options": { "connectionTimeoutMillis": 2500 } } }
}
```
