---
id: typeorm-scope-unverified
title: typeorm-scope-unverified
description: "A TypeORM operation lacks the row scope required by the declared policy."
checker: security
group: "Rules"
impact: high
fixable: none
---

## What it flags

A TypeORM call on an entity named in `typeormScopes` must pin the configured property to the scalar returned by the trusted helper. The entity comes from a `Repository<Invoice>` (or a class extending it) or from the entity argument of an `EntityManager` or `DataSource` call.

- Reads: `find`, `findOne`, `findOneOrFail`, `findAndCount`, `count`, `exists`, the `findBy`/`countBy`/`existsBy` family and `sum`, `average`, `minimum` and `maximum` need `where.organizationId` set to the helper's value. A `where` array is an OR, so every element needs it. `relations` or `join` load related rows, which are reported for a separate review.
- Writes: `update`, `delete`, `softDelete`, `restore`, `increment` and `decrement` need the same criteria; `update` may not move the row to another scope, and each `insert` row must set the property from the helper. `updateAll`, `deleteAll` and `clear` always report.
- Select QueryBuilders from `createQueryBuilder('i')`, once executed with `getMany`, `getOne`, `getCount` and similar, verify only `where('i.organizationId = :org', { org: requireOrg() })` (or `andWhere`). A later `where()` replaces earlier conditions. The scanner checks the last binding for each parameter, including changes from `andWhere`, `setParameter` and `setParameters`. Unverified bindings, `orWhere` and joins require review.

Not checked: `save` and `remove` (the entity instance carries its ownership from elsewhere), raw `query()` SQL, update and delete QueryBuilders, and `Brackets`. Find operators such as `Equal(requireOrg())` are not recognized as proof; write the value directly.

Contextual findings are excluded from the default security exit status. Use `--all-findings` to include them in the report and apply the configured failure threshold.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

```json
{
  "performance": {
    "typeormScopes": {
      "Invoice": { "field": "organizationId", "from": "@app/auth", "export": "requireOrg" }
    }
  }
}
```

With this policy, `invoices.find({ where: { organizationId: requireOrg() } })` verifies the row scope when types are available and strict null checks are enabled. The check assumes the helper authenticates the caller.
