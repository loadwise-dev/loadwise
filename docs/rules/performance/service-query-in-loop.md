---
id: service-query-in-loop
title: service-query-in-loop
description: "A loop calls a project function that runs several database operations per item."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

A call in a loop reaches several database operations through a project function, so the loop pays round trips for every item.

The operations are recognized from the package that declares the method: Prisma, TypeORM, Sequelize, Mongoose, Drizzle, MikroORM, Payload, Knex, Kysely, Objection, pg, postgres.js tagged templates, mysql2, the MongoDB driver, Redis (ioredis and node-redis) and BullMQ queues. A Knex or Objection chain counts once, at the step that ends it, so a builder that is only turned into SQL (`toSQL()`) is not an operation. A MongoDB `find()` or `aggregate()` costs its round trip when the cursor is read with `toArray()`. better-sqlite3 is left out because it runs in process and synchronously, with no round trip to save.

Without driver typings, the rule also follows a constant initialized with `db.collection('name')` when the source identifies the receiver as a MongoDB `Db`. This includes a `Db` type imported from `mongodb`, a database obtained from a driver-created client, or a database passed to the legacy `MongoClient.connect()` callback. An injected receiver with no driver evidence stays quiet even if the package declares `mongodb`. A chained or constant-aliased `find()` or `aggregate()` cursor counts when its `toArray()` runs.

The source-only check can also follow a MongoDB 2.x connection from a private package entry through direct DAO constructors and a cursor callback. It requires the cursor and per-row lookup to use the same database.

The rule can flag a consumed Medusa internal service list through an `IMedusaInternalService` type annotation imported from the Medusa SDK. This is contextual advice until the registered implementation is known. A selector that already batches the items stays quiet.

## How to review or fix

Add a batch variant. Test, seed, benchmark and script sources get a softer note.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "service-query-in-loop": "off" }
}
```
