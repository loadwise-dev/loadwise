---
section: Fixed
---

- Redis loop fixes offer MSET only for plain two-argument SET calls (a SET with options such as EX or NX gets a pipeline), and multi-key rewrites note the Redis Cluster hash-slot requirement.
- Migration fixes no longer splice NOT VALID into an ADD COLUMN with an inline constraint.
- The bcrypt fix declines a one-argument hashSync, merges the async binding into the existing import or require, and marks the parallel map rewrite for review.
- Prisma loop fixes keep relation writes out of createMany, mark loop createMany and loop transactions for review, and leave interactive transaction clients alone.
- Batched lookups over non-unique keys keep the row the per-item query returned, Drizzle lookups keep `undefined` for a missing row, and list reads group rows in one pass.
- Loop and hoisting fixes are withheld when they would delete comments, move clock reads, skip an optional-chain short circuit, read a body-local key early or hand an event handler's event to other code.
- Promise combinator fixes are marked for review for allSettled and writes, find-and-update methods are no longer treated as reads, and guard-query keys from several fields no longer collide.
- The Redis counter rewrite rethrows a failed INCR from the transaction reply, Knex folder fixes follow the knexfile's module style, Drizzle index fixes stop reusing a migrations folder from an earlier run, and the insert-id helper import carries `.js` where the file uses extensions.
- Guard-query keys from several fields keep an `undefined` field apart from `null` and accept BigInt values, passive-listener fixes also decline handlers that pass the event on through `arguments` or after a `this` parameter, Redis GETDEL and GETSET count as writes when batching loop reads, the insert-id helper import also follows relative re-exports and a Node16 or NodeNext tsconfig, and generated row grouping pushes onto each group instead of copying it per row.
