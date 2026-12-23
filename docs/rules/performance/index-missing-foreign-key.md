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

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-missing-foreign-key": "off" }
}
```
