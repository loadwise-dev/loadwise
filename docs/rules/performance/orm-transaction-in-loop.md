---
id: orm-transaction-in-loop
title: orm-transaction-in-loop
description: "A loop calls a helper that opens one database transaction per item."
checker: performance
group: "ORM and query integrity checks"
impact: high
fixable: manual
related: [typeorm-transaction-in-loop, service-query-in-loop, orm-query-in-loop]
---

## What it flags

A loop that calls, once per item, a private method of the same class whose work is opening a database transaction. Each call pays a transaction start and commit round trip on top of the work inside. The helper counts when it runs:

- Prisma `$transaction(...)`, interactive or batch;
- MikroORM `em.transactional(...)`;
- Knex, Objection, Drizzle and Sequelize `transaction(callback)`;
- Kysely `db.transaction().execute(callback)`;
- postgres.js `sql.begin(callback)`;
- Mongoose `connection.transaction(...)` and Mongoose or MongoDB `session.withTransaction(...)`;
- an unmanaged transaction it opens and commits: pg `BEGIN` and `COMMIT`, mysql2 `beginTransaction()` and `commit()`, or a Knex or Sequelize transaction object.

The helper can also keep the transaction's result in a local before returning it (`const result = await db.transaction(...)`). Each library needs evidence from its types. The loop shapes are the ones [`typeorm-transaction-in-loop`](typeorm-transaction-in-loop.md) uses for TypeORM: a `for...of`, an index loop over `.length`, or an array callback; retry and polling loops, a loop that breaks after one item, helpers that receive a whole batch, public or decorated methods and deferred calls are left alone. When a per-item `try`/`catch` keeps one failed item from undoing the others, the message says so and does not suggest one transaction around the loop.

Not covered: a transaction opened directly in the loop body (only the helper shape is checked, as for TypeORM), and better-sqlite3, whose `db.transaction(fn)` runs in process without a network round trip.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Open one transaction around the loop, or process bounded chunks with one batched write per chunk. Keep per-item transactions where one failed row must not roll back the others; then cut the round trips inside each item instead (load the per-item reads in bulk before the loop).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-transaction-in-loop": "off" }
}
```
