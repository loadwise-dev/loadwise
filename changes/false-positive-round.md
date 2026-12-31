---
section: Fixed
---

- `prisma-raw-unsafe-dynamic` no longer lists statements whose identifiers go through Knex bindings, and `mongoose-missing-lean` no longer reports schemas whose `toObject` options add virtuals.
- Password-hash findings no longer cover test sources, and child-process findings no longer cover developer scripts.
