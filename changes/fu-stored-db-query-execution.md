---
section: Changed
---

- `guard-query-per-request` follows local Knex and Objection builders and MongoDB cursors to later reads. `list-count-per-request` recognizes a MongoDB list cursor read after saving it in a local constant.
- Both rules keep following a saved builder or cursor through conditional reads, discarded read promises, `for await` cursors, helpers that return or are declared with the handle, and deferred callbacks.
