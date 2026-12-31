---
id: index-missing-filter
title: index-missing-filter
description: "A query filters on a column that no index leads with."
checker: performance
group: "Schema-aware index checks"
impact: high
fixable: inline
---

## What it flags

A query filters on a column that no index leads with.

This rule is hidden by default except when Loadwise confirms the following behavior. The query selects the rows of one account or one parent row through a foreign key that no index starts with, so every row in the table is read to find them. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-missing-filter": "off" }
}
```
