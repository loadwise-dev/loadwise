---
id: sequelize-scope-unverified
title: sequelize-scope-unverified
description: "A Sequelize model call lacks the row scope required by the declared policy."
checker: security
group: "Rules"
impact: high
fixable: none
---

## What it flags

A static Sequelize model call on a model named in `sequelizeScopes` (by class name, or by the name given to `sequelize.define`) must pin the configured attribute to the scalar returned by the trusted helper.

- `findAll`, `findOne`, `findAndCountAll`, `count`, `destroy`, `restore`, `findOrCreate`, `max`, `min`, `sum`, `increment`, `decrement` and `update` need `where.organizationId` set to the helper's value, directly, through `{ [Op.eq]: value }`, inside `[Op.and]`, or in every branch of `[Op.or]`. `include` loads associations, which are reported for a separate review.
- For `findOrCreate`, any `defaults` must leave the scoped field alone or set it to the trusted helper’s result. Spreads and computed keys require review.
- `update` may not move the row to another scope; `create` and each `bulkCreate` row must set the attribute from the helper.
- `findByPk` reports: a primary key lookup does not prove the scope.

A model with a `defaultScope` in its `init` or `define` options or a `@DefaultScope` decorator is trusted to apply the scope. The checker also trusts an explicit project scope such as `Model.scope('tenant')`. Calls to `unscoped()`, `scope()`, `scope(null)`, `scope(undefined)` and `scope([])` remove that trust. Raw `sequelize.query` SQL is not checked.

Contextual findings are excluded from the default security exit status. Use `--all-findings` to include them in the report and apply the configured failure threshold.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

```json
{
  "performance": {
    "sequelizeScopes": {
      "Invoice": { "field": "organizationId", "from": "@app/auth", "export": "requireOrg" }
    }
  }
}
```

With this policy, `Invoice.findAll({ where: { organizationId: requireOrg() } })` verifies the row scope when types are available and strict null checks are enabled. The check assumes the helper authenticates the caller.
