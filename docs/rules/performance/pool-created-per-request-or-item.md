---
id: pool-created-per-request-or-item
title: pool-created-per-request-or-item
description: "A database, Redis, S3, OpenAI, Anthropic or Stripe client or pool is created on a per-request or per-item path."
checker: performance
group: "Source checks"
impact: critical
fixable: inline
related: [pg-unreleased-checkout]
---

## What it flags

A recognized client or pool is created on a repeated path (a loop, an array callback or an inline route handler), or a chained pg checkout loses the client reference. Scope reuse to the right credentials and release checked-out clients.

For [Prisma 8 SQL](/guides/prisma-typeorm-drizzle#prisma-8), the rule recognizes the default client factories from the `/runtime` entry points of `@prisma/orm-postgres`, `@prisma/orm-sqlite`, `@prisma/orm-mysql` and `@prisma/orm-mariadb`. Creating a PostgreSQL client with `postgres({ contract, url })` in each request can trigger the rule. Calling `.connect()` per request on a shared `postgresServerless(...)` client is quiet.

Other recognized creations, each verified against the package's own typings:

- pg `new Pool()`, Prisma `new PrismaClient()`, MongoDB `new MongoClient()`, node-redis `createClient()`;
- ioredis `new Redis()` and `new Cluster()`;
- mysql2 (callback and promise API) `createPool()`, `createConnection()` and `createPoolCluster()`;
- postgres.js `postgres()`, Knex `knex()`, Sequelize `new Sequelize()` (including `@sequelize/core` and `sequelize-typescript`), TypeORM `new DataSource()`, MikroORM `MikroORM.init()`, Mongoose `createConnection()` and better-sqlite3 `new Database()`;
- Drizzle `drizzle(url)` or `drizzle({ connection })` from `node-postgres`, `postgres-js`, `mysql2` and `better-sqlite3`; `drizzle(pool)` and `drizzle({ client })` wrap an existing client and are not reported;
- the S3, OpenAI, Anthropic and Stripe SDK clients.

A creation memoized into a longer-lived binding (`shared ??= new Pool()`, `if (!shared) shared = ...`) is not reported. Kysely is not checked: `new Kysely()` wraps the dialect's pool, and a pool built inline for it is reported where it is constructed. The fix that hoists a creation to module scope is not offered for TypeORM data sources (initialized once) or Drizzle instances (closed through `$client`).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pool-created-per-request-or-item": "off" }
}
```
