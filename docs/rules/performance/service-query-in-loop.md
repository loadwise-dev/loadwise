---
id: service-query-in-loop
title: service-query-in-loop
description: "A function called in a loop can reach database, cache, or queue operations while processing an item."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

A project function called in a loop can run database, cache, or queue operations while processing an item. The diagnostic lists operations it can verify and flags incomplete inspection. The branches taken at runtime determine which calls actually run.

For example, a `for (const row of rows)` loop can trigger a default finding when it awaits `this.users.lookup(row.userId)` on a readonly injected service. Loadwise checks for an undecorated async method that directly returns a Prisma `findUnique({ where: { id: userId } })` call using the supplied key. The await prevents successive iterations from sharing a batch in the same tick. Other unique fields and additional query options need separate review.

If Mongoose declarations are unavailable, Loadwise can still follow a model field declared with a Mongoose import. It checks whether the query is consumed, for example with `await` or `.exec()`. Building a lazy query alone does not count as a database call.

The operations are recognized from the package that declares the method: Prisma, TypeORM, Sequelize, Mongoose, Drizzle, MikroORM, Payload, Knex, Kysely, Objection, pg, postgres.js tagged templates, mysql2, the MongoDB driver, Redis (ioredis and node-redis) and BullMQ queues. A Knex or Objection chain counts once, at the step that ends it, so a builder that is only turned into SQL (`toSQL()`) is not an operation. A MongoDB `find()` or `aggregate()` costs its round trip when the cursor is read with `toArray()`. better-sqlite3 is left out because it runs in process and synchronously, with no round trip to save.

Without driver typings, the rule also follows a constant initialized with `db.collection('name')` when the source identifies the receiver as a MongoDB `Db`. This includes a `Db` type imported from `mongodb`, a database obtained from a driver-created client, or a database passed to the legacy `MongoClient.connect()` callback. An injected receiver with no driver evidence stays quiet even if the package declares `mongodb`. A chained or constant-aliased `find()` or `aggregate()` cursor counts when its `toArray()` runs.

The source-only check can also follow a MongoDB 2.x connection from a private package entry through direct DAO constructors and a cursor callback. It requires the cursor and per-row lookup to use the same database.

For Bookshelf plugins, the rule checks for an awaited `findOne` that reads a field from each row in a `findAll` collection. It requires a runtime Bookshelf dependency, documented model parameters and stable private fields. Confirm that the plugin performs a database read before batching the lookups.

The rule treats an imported Medusa `IMedusaInternalService` annotation alone as contextual evidence. A direct list call in a method decorated with the framework's `InjectTransactionManager` can produce a default warning when the module registers the matching entity and assigns the service from a constructor dependency. Check runtime overrides and caching before batching. A selector that already batches the items stays quiet.

For Payload source projects, the checker can follow `BasePayload.findByID` through its local wrapper to a collection operation. When the caller supplies no document and both the draft and regular branches await database adapter reads, the loop can issue a query per eligible ID. Check access rules and hooks before batching. A supplied document, unresolved options spread or early cache return in the wrapper keeps this path contextual.

This rule is hidden by default except when Loadwise confirms the following behavior. Each matching iteration awaits a database read keyed by the current row before the loop can advance. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider a batch variant when it preserves branch conditions, per-item validation, input order, failure handling and transaction scope. Batch only the items that would take each operation's branch. Test, seed, benchmark and script sources get a softer note.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "service-query-in-loop": "off" }
}
```
