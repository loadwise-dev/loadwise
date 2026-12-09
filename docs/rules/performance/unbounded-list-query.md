---
id: unbounded-list-query
title: unbounded-list-query
description: "A request handler returns query results without an apparent row limit."
checker: performance
group: "Source checks"
impact: high
fixable: manual
---

## What it flags

A Prisma, TypeORM, Drizzle or pg list query has no `take` or `limit` and its rows are returned from a request handler. Unique-key lookups are skipped; one-hop service findings require contextual mode. A page size taken straight from request input with no upper cap is reported too.

The list check also covers these JavaScript and TypeScript clients, recognized from their package types:

- MikroORM `find()` and `findAll()` on an `EntityManager` or `EntityRepository` from `@mikro-orm/core` without a `limit` option. A filter that is an array of literal keys, or one that pins a unique column, is skipped.
- Drizzle relational queries (`db.query.<table>.findMany()`) without a `limit`.
- Supabase reads built from `from(...).select(...)` on a `SupabaseClient` that are awaited or otherwise consumed and returned from a request handler. Chains that call `range()`, `limit()`, `single()` or `maybeSingle()`, and `select()` calls with `{ head: true }`, are skipped. The server-side row cap depends on your deployment settings, so set a bounded range or limit and return pagination metadata.
- Query builders and drivers that carry no schema, reported as contextual because a filter on a unique column other than `id` cannot be ruled out:
  - Knex chains that start from `knex('table')` (including a bare `await knex('table')`) or use `from()`, and Objection `Model.query()` chains, that only select, filter, order or join, with no `where('id', …)`. An id filter that excludes rows, such as `whereNot('id', …)` or `where('id', '!=', …)`, still lists them. Knex, Objection and Kysely ID-list filters report request-derived lists without a length cap.
  - Kysely `selectFrom(…).execute()` with no `limit()`, `top()`, `groupBy()` or aggregate `select`; `where('id', '>', …)` does not pin a row.
  - MongoDB driver `collection.find(filter).toArray()` with no `limit` (as a cursor step or option; a limit of `0` means none) and no `_id` equality filter. `skip()` and excluding an id do not bound the rows. An `_id: { $in: ids }` filter is reported when the list comes from request input with no length cap, even with an additional operator.
  - mysql2 `query()`/`execute()`, better-sqlite3 `prepare(…).all()` and postgres.js sql`…` queries whose literal `SELECT` (or `WITH … SELECT`) text has no `LIMIT`, aggregate or `WHERE id = ?`. Projection and filter subqueries, including `WITH` bodies, do not cap the outer query. SQL comments and quoted text are ignored, including MySQL backticks, `#` comments and backslash-escaped strings. A postgres.js query with a nested sql`…` fragment is skipped, since the fragment may add the limit.

  A chain with any other step (such as `modify()`, `$if()` or a conditional builder) is skipped. Objection `$relatedQuery()` lists rows of one parent and is not checked. A page size from request input on a Kysely, Objection, MongoDB driver or MikroORM query builder `limit()`, a MongoDB driver `find(filter, { limit })` option and a postgres.js `limit ${…}` value is checked like the other `limit()` calls.

  Not covered: Knex `whereRaw()` steps, whose raw text may pin a row, and Kysely `distinctOn()`, which returns one row per distinct value like an aggregate.

- Elasticsearch `search()` calls on a `Client` from `@elastic/elasticsearch` whose `size` or `from` (top-level or inside `body`) traces to request input with no local upper bound. Cap the size, and cap the offset or switch to cursor pagination. This window check does not apply to OpenSearch clients.

Wrappers and custom clients with the same method names are not recognized.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-list-query": "off" }
}
```
