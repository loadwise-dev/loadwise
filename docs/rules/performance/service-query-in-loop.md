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

## How to review or fix

Add a batch variant. Test, seed, benchmark and script sources get a softer note.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "service-query-in-loop": "off" }
}
```
