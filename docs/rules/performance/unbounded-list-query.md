---
id: unbounded-list-query
title: unbounded-list-query
description: "A request handler returns query results without an apparent row limit."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

A Prisma Client, TypeORM, Drizzle or pg list query has no `take` or `limit` and its rows are returned from a request handler. The Prisma check targets Prisma Client's `findMany()`. It does not cover Prisma 8 collection calls to `.all()`. Unique-key lookups are skipped. One-hop service findings require contextual mode. A page size taken straight from request input with no upper cap is reported too.

TypeORM lists are `find`, `findBy`, `findAndCount` and `findAndCountBy` on a repository or an `EntityManager` (`manager.find(Item, options)`). Of TypeORM's operators only `Equal`, and `In` over a literal list, pin rows, so a filter such as `id: MoreThan(cursor)` or `id: Not(id)` is still reported. A Drizzle `where(and(...))` is skipped when one of its conditions pins a unique column.

A query matched against an id list is skipped when an `if` on the list's length caps it at 2 or more before the query runs, as in `if (ids.length > 100) throw ...`. A service method called from a handler is assumed to page its query when one of its parameter names contains a paging word such as `page`, `pageSize`, `limit`, `take`, `cursor`, `offset` or `skip`, or is exactly `first` or `size`.

The list check also covers these JavaScript and TypeScript clients, recognized from their package types:

- MikroORM `find()` and `findAll()` on an `EntityManager` or `EntityRepository` from `@mikro-orm/core` without a `limit` option. A filter that is an array of literal keys, or one that pins a unique column, is skipped.
- Drizzle relational queries (`db.query.<table>.findMany()`) without a `limit`.
- Supabase reads built from `from(...).select(...)` on a `SupabaseClient` that are awaited or otherwise consumed and returned from a request handler. Chains that call `range()`, `limit()`, `single()` or `maybeSingle()`, and `select()` calls with `{ head: true }`, are skipped. The server-side row cap depends on your deployment settings, so set a bounded range or limit and return pagination metadata.
- Query builders and drivers that carry no schema, reported as contextual because a filter on a unique column other than `id` cannot be ruled out:
  - Knex chains that start from `knex('table')` (including a bare `await knex('table')`) or use `from()`, and Objection `Model.query()` chains, that only select, filter, order or join, with no `where('id', …)`. An id filter that excludes rows, such as `whereNot('id', …)` or `where('id', '!=', …)`, still lists them. Knex, Objection and Kysely ID-list filters report request-derived lists without a length cap.
  - Kysely `selectFrom(…).execute()` with no `limit()`, `top()`, `groupBy()` or aggregate `select`; `where('id', '>', …)` does not pin a row.
  - MongoDB driver `collection.find(filter).toArray()` with no `limit` (as a cursor step or option; a limit of `0` means none) and no `_id` equality filter. `skip()` and excluding an id do not bound the rows. An `_id: { $in: ids }` filter is reported when the list comes from request input with no length cap, even with an additional operator.
  - mysql2 `query()`/`execute()`, better-sqlite3 `prepare(…).all()` and postgres.js sql`…` queries whose literal `SELECT` (or `WITH … SELECT`) text has no `LIMIT`, aggregate or `WHERE id = ?` (also after `AND`, as in `WHERE org_id = ? AND id = ?`). Projection and filter subqueries, including `WITH` bodies, do not cap the outer query. SQL comments and quoted text are ignored, including MySQL backticks, `#` comments and backslash-escaped strings. A postgres.js query with a nested sql`…` fragment is skipped, since the fragment may add the limit.

  A chain with any other step (such as `modify()`, `$if()` or a conditional builder) is skipped. Objection `$relatedQuery()` lists rows of one parent and is not checked. A page size from request input on a Kysely, Objection, MongoDB driver or MikroORM query builder `limit()`, a MongoDB driver `find(filter, { limit })` option and a postgres.js `limit ${…}` value is checked like the other `limit()` calls.

  Not covered: Knex `whereRaw()` steps, whose raw text may pin a row, and Kysely `distinctOn()`, which returns one row per distinct value like an aggregate.

- Elasticsearch `search()` calls on a `Client` from `@elastic/elasticsearch` whose `size` or `from` (top-level or inside `body`) traces to request input with no local upper bound. Cap the size, and cap the offset or switch to cursor pagination. This window check does not apply to OpenSearch clients.

Wrappers and custom clients with the same method names are not recognized.

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, inline and local callbacks registered on a proven Koa app or router that use `ctx` (`ctx.request`, `ctx.query`, `ctx.params`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (generated route types, or files under `app/routes/` with an adapter import or a return through React Router's imported `data()`), Nuxt and h3 `defineEventHandler`, `eventHandler` and `defineCachedEventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. AdonisJS route callbacks also count: an inline function passed after a string-literal path to `get`, `post`, `put`, `patch`, `delete`, `any`, `head`, `options` or `route`, when its first parameter is typed as the AdonisJS `HttpContext` (or `HttpContextContract`), or when the router is a value import from `@adonisjs/core/services/router`, `@adonisjs/http-server` or `@ioc:Adonis/Core/Route` and the first parameter destructures `request`, `response` or `params` or, left untyped, reads `.request`, `.response` or `.params` from it in the callback's own body. AdonisJS detection uses the controller path or the route registration and the context signature; route methods are matched by name, and a callback passed to an AdonisJS route by reference is not recognized. Inline or local callbacks work with the h3 factories, including the object form `defineEventHandler({ handler })`. Cross-module callbacks are outside these patterns. Rows reach the response when they are returned, passed to `res.json()`-style calls, SvelteKit or Remix `json()`, React Router `data()`, h3's `send(event, rows)`, an AdonisJS `response.ok()`/`created()`/`accepted()` sender, or assigned to Koa's `ctx.body` or `ctx.response.body`.

For SQL `UNION` queries, an ID condition or a scalar aggregate bounds only its own branch. A final `LIMIT` can bound the combined result. A window expression such as `COUNT(*) OVER ()` retains each row, even when a `FILTER` limits which rows contribute to the count.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-list-query": "off" }
}
```
