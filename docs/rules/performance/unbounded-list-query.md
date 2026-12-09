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
  - Knex chains that start from `knex('table')` or use `from()`, and Objection `Model.query()` chains, that only select, filter, order or join, with no `where('id', …)`.
  - Kysely `selectFrom(…).execute()` with no `limit()`, `top()`, `groupBy()` or aggregate `select`.
  - MongoDB driver `collection.find(filter).toArray()` with no `limit` (as a cursor step or option) and no `_id` filter.
  - mysql2 `query()`/`execute()`, better-sqlite3 `prepare(…).all()` and postgres.js sql`…` queries whose literal `SELECT` text has no `LIMIT`, aggregate or `WHERE id = ?`. A postgres.js query with a nested sql`…` fragment is skipped, since the fragment may add the limit.

  A chain with any other step (such as `modify()`, `$if()` or a conditional builder) is skipped. Objection `$relatedQuery()` lists rows of one parent and is not checked. A page size from request input on a Kysely, Objection, MongoDB driver or MikroORM query builder `limit()` is checked like the other `limit()` calls.

- Elasticsearch `search()` calls on a `Client` from `@elastic/elasticsearch` whose `size` or `from` (top-level or inside `body`) traces to request input with no local upper bound. Cap the size, and cap the offset or switch to cursor pagination. This window check does not apply to OpenSearch clients.

Wrappers and custom clients with the same method names are not recognized.

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, inline and local callbacks registered on a proven Koa app or router that use `ctx` (`ctx.request`, `ctx.query`, `ctx.params`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (generated route types, or files under `app/routes/` with an adapter import or a return through React Router's imported `data()`), Nuxt and h3 `defineEventHandler`, `eventHandler` and `defineCachedEventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. AdonisJS detection uses the controller path and context signature. Inline or local callbacks work with the h3 factories, including the object form `defineEventHandler({ handler })`. Cross-module callbacks are outside these patterns. Rows reach the response when they are returned, passed to `res.json()`-style calls, SvelteKit or Remix `json()`, React Router `data()`, h3's `send(event, rows)`, an AdonisJS `response.ok()`/`created()`/`accepted()` sender, or assigned to Koa's `ctx.body` or `ctx.response.body`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unbounded-list-query": "off" }
}
```
