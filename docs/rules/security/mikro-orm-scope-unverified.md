---
id: mikro-orm-scope-unverified
title: mikro-orm-scope-unverified
description: "A MikroORM operation lacks the row scope required by the declared policy."
checker: security
group: "Rules"
impact: high
fixable: none
---

## What it flags

A MikroORM `EntityManager` or `EntityRepository` call on an entity named in `mikroOrmScopes` must pin the configured property to the scalar returned by the trusted helper.

- `find`, `findOne`, `findOneOrFail`, `findAndCount`, `count`, `nativeDelete`, `nativeUpdate` and `findAll({ where })` need a filter whose top-level property (or `{ $eq: value }`) is the helper's value, inside `$and`, or in every `$or` branch. A primary key passed instead of a filter object reports.
- `populate` loads relations, which are reported for a separate review; `nativeUpdate` may not move the row to another scope.

A default `@Filter` can supply the scope if its `cond` object or expression-bodied arrow function constrains the configured field to the trusted helper’s result. The scanner needs explicit call options without a `filters` override, or no options. Filters registered globally with `em.addFilter` or in the ORM config, `em.create`/`persist` flows and the QueryBuilder are not checked.

Contextual findings are excluded from the default security exit status. Use `--all-findings` to include them in the report and apply the configured failure threshold.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

```json
{
  "performance": {
    "mikroOrmScopes": {
      "Invoice": { "field": "organizationId", "from": "@app/auth", "export": "requireOrg" }
    }
  }
}
```

With this policy, `em.find(Invoice, { organizationId: requireOrg() })` verifies the row scope when types are available and strict null checks are enabled. The check assumes the helper authenticates the caller.
