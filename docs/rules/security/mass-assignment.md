---
id: mass-assignment
title: mass-assignment
description: "An unfiltered request body reaches a persistence operation."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

The whole request body reaches a database write, or an entity that the ORM persists later:

- Prisma `create`, `update`, `upsert` and the `*Many` writes, through `data`;
- TypeORM `save`, `insert`, `create`, `upsert`, `update` and `merge`;
- Mongoose `create`, `new Model(...)`, `set`, `Object.assign(document, ...)`, `findByIdAndUpdate`, `findOneAndUpdate`, `update`, `updateOne`, `updateMany` and `replaceOne`;
- Sequelize `create`, `update` and `bulkCreate` without a `fields` option;
- Drizzle `insert(t).values(...)` and `update(t).set(...)`;
- Knex `insert`, `update` and `onConflict().merge(...)`;
- Kysely `insertInto(t).values(...)` and `updateTable(t).set(...)`;
- MikroORM `em.create(Entity, ...)`, `repository.create(...)`, `em.assign(entity, ...)` and `wrap(entity).assign(...)`;
- Objection `insert`, `patch`, `update`, `insertGraph`, `upsertGraph` and their `AndFetch` forms;
- the MongoDB driver `insertOne`, `replaceOne`, `findOneAndReplace`, and `updateOne`, `updateMany` or `findOneAndUpdate` with the body as `$set`, `$setOnInsert` or the whole update;
- mysql and mysql2 `query` with literal SQL text whose `SET ?` or `ON DUPLICATE KEY UPDATE ?` placeholder binds the body, since the driver expands an object into a column for each key;
- postgres.js `` sql`insert into t ${sql(body)}` `` and `` sql`update t set ${sql(body)}` ``.

Decorated DTO classes, schema parses and explicit field picks are clean, as are postgres.js `sql(body, 'name', 'email')` with named columns and mysql2 `execute`, which does not expand objects. A query builder or driver is recognised only through its import, a `const` created by its factory, or its installed types, so an untyped receiver stays quiet.

Not covered: node-postgres and better-sqlite3 bind only positional values or the named parameters a statement lists, so a body object never becomes a column list. Redis has no column model, so `hset(key, body)` is a different problem.

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation only in server modules: the exported verb handlers (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) and `fallback` in `+server` files, `load` in `+page.server` and `+layout.server` files, and each entry of `export const actions` in `+page.server` files. A value export such as `export { handle as GET }` counts like the `export` keyword. An `actions` entry may name a function declared elsewhere in the module, including through TypeScript expression wrappers. The rule traces `url.href`. It leaves out `url.origin` and `url.host` because their source depends on the deployment's origin and proxy settings. A `load` in a universal `+page.ts` or `+layout.ts` does not count: it is also bundled for the browser, so it cannot use a server-side database client. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler`, or inside a function of the same file passed to one by name, including through TypeScript expression wrappers, in files under `server/api/`, `server/routes/` or `server/middleware/`. Imports from `#imports` count the same way, and imports from `h3` or `nitropack` count anywhere, also through a namespace import such as `h3.getQuery(event)`; `getRequestURL(event)` is request data for its path, query and `href`, not its `origin` or `host`; a helper of that name the project declares itself, or imports from any other module, does not count. AdonisJS counts through a parameter typed `HttpContext` from `@adonisjs/core/http` (`HttpContextContract` from `@ioc:Adonis/Core/HttpContext` in v5), or through a destructured `{ request }` or `{ params }` first parameter of a class method under `app/controllers/` when that parameter has no type annotation or is typed `any`. `request.only([...])` is an explicit field pick, so its result is request text but not the whole body. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` are not supported as sources yet: their results still hold request data, but they are not traced.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mass-assignment": "off" }
}
```
