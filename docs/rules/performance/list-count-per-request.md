---
id: list-count-per-request
title: list-count-per-request
description: "A list endpoint runs a full count query on every request."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A request handler that pages rows also runs a full count (`count`, `findAndCount`, `countDocuments`, `select count(...)`) and returns the total. Cached and first-page-only counts are skipped; counts filtered by an id column, and counts with the same `where` as a list limited to one page (`take`/`limit`), are contextual. A serial count then page is `count-then-page-serial` instead.

Counts recognized, each only when its type comes from the library:

- Prisma `count`, TypeORM `count`/`countBy`/`findAndCount`/`getManyAndCount`, Sequelize `count`/`findAndCountAll`, Drizzle `count()`, Mongoose `countDocuments`, and node-postgres `select count(...)` text;
- MikroORM `count` and `findAndCount`;
- the MongoDB driver's `countDocuments`;
- Objection `resultSize()`, and `page()` or `range()`, whose `total` is the count;
- Knex `count`/`countDistinct` on a builder without `groupBy`;
- Kysely `fn.count`/`fn.countAll` selected by a query that ends in `execute`, `executeTakeFirst` or `executeTakeFirstOrThrow`; a count in a subquery is skipped;
- mysql2 `query`/`execute` with `SELECT COUNT(...)` text and no `GROUP BY`. A handler only counts as paging when another mysql2 query in it has `LIMIT` text.

For Knex, Kysely and mysql2 the total is followed when the first row is destructured, as in `const [{ total }] = await knex('users').count('* as total')`.

Not checked: postgres.js, whose queries are tagged templates rather than calls; better-sqlite3, which runs in process with no network round trip; and Redis, which is the cache this rule recommends.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "list-count-per-request": "off" }
}
```
