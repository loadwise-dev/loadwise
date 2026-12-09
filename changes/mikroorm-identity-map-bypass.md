---
section: Added
---

Performance rule `mikroorm-missing-identity-map-bypass` reports a MikroORM `em.find()`, `em.findAll()` or `em.findAndCount()` whose result is only returned from a request handler or serialized without `disableIdentityMap: true`, so every entity is tracked for changes a read-only response never makes. A destructured or stored `findAndCount` tuple counts, as do a result nested in a returned or serialized literal, a `.then()` callback, an inline indexed result and a Koa `ctx.body` assignment. It stays quiet when the result is changed, populated or locked, when an entity or a member of one is handed to another call or persisted, when the handler writes the response body again, or when the options or the receiver cannot be read; an unrelated flush or persist elsewhere in the handler does not hide the finding. No fix: untracked entities are not flushed, and the same row read twice gives two objects.
