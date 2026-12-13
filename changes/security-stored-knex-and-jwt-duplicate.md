---
section: Fixed
---

- `knex-scope-unverified` now checks a Knex builder stored in a `const` and awaited or returned later, such as `const q = db('invoice'); if (status) q.where('status', status); return await q;`. A statement-level `q.where(...)` that pins the configured column still proves the scope; otherwise the finding is contextual, because a `where` inside a condition applies on some paths only. Any other reference to the builder before it runs, such as passing it to a helper, using it in a callback (`ids.forEach((id) => q.orWhere('id', id))`) or in `all && q.orWhere(...)`, also makes the finding contextual.
- A weak literal JWT key such as `jwt.sign(payload, 'secret')` is reported once, as `jwt-weak-secret-literal`, instead of also as `hardcoded-secret`. Other literal signing keys, including strong JWT keys, are still reported as `hardcoded-secret`.
