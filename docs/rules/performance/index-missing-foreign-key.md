---
id: index-missing-foreign-key
title: index-missing-foreign-key
description: "A foreign key column in the schema has no index."
checker: performance
group: "Schema-aware index checks"
impact: high
fixable: inline
---

## What it flags

A foreign key column has no index.

For a [Prisma 8 PostgreSQL contract](/guides/prisma-typeorm-drizzle#schema-checks), Loadwise accounts for the index that Prisma supplies by default on relation fields. If you set `index: false` on `@relation` and keep the foreign key, check for another index that starts with the referencing columns. An uncovered foreign key can trigger this rule.

This rule is hidden by default except when Loadwise confirms the following behavior. Deleting an account cascades through this required foreign key and no index starts with it, so that delete reads the whole table. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-missing-foreign-key": "off" }
}
```
