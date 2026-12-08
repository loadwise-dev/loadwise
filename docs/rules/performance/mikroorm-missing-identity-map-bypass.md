---
id: mikroorm-missing-identity-map-bypass
title: mikroorm-missing-identity-map-bypass
description: "A MikroORM EntityManager read is only returned or serialized but still tracks every entity in the identity map."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
related: [mongoose-missing-lean]
---

## What it flags

A MikroORM `em.find()`, `em.findAll()` or `em.findAndCount()` whose result is only returned from a request handler or JSON-serialized (`res.json`, `JSON.stringify`), when its options do not set `disableIdentityMap: true`. Each loaded entity is registered in the identity map and snapshotted for change tracking, work a read-only response never uses.

The rule stays quiet when:

- the result is assigned, mutated, passed to another function or has an entity method called on it;
- the function holding the read calls `flush`, `persist`, `assign`, `wrap`, `merge` or `remove`;
- the options set `populate`, `lockMode` or an explicit `disableIdentityMap` value, or are not an object literal (a variable, a spread or a computed key);
- the receiver cannot be identified as an `EntityManager` from MikroORM's types or a typed `@mikro-orm/*` import;
- the result is returned from a function that is not a request handler, since its caller may change and flush the entities.

Calling the built-in `Object.assign` with only fresh object literals holding literal properties does not count as entity persistence.

## How to review or fix

Pass `disableIdentityMap: true` in the read's options. The entities are then not tracked: changes made to them are not saved by `em.flush()`, and reading the same row twice gives two different objects. Keep the identity map when the read refreshes managed entities or anything later in the request changes or compares these entities.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mikroorm-missing-identity-map-bypass": "off" }
}
```
