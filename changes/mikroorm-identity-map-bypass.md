---
section: Added
---

Performance rule `mikroorm-missing-identity-map-bypass` reports a MikroORM `em.find()`, `em.findAll()` or `em.findAndCount()` whose result is only returned from a request handler or serialized without `disableIdentityMap: true`, so every entity is tracked for changes a read-only response never makes. A destructured or stored `findAndCount` tuple counts, and a Koa `ctx.body` assignment is serialization. It stays quiet when the result is changed, persisted, populated or locked, when an entity or a member of one is handed to another call, or when the options or the receiver cannot be read. No fix: untracked entities are not flushed, and the same row read twice gives two objects.
