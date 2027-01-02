---
id: graphql-n-plus-one-resolver
title: graphql-n-plus-one-resolver
description: "A GraphQL field resolver executes a database or HTTP query per parent item without DataLoader batching."
checker: performance
group: "Source checks"
impact: high
fixable: manual
---

## What it flags

A GraphQL field resolver executes a database or HTTP query per parent item without `DataLoader` `.load()` batching.

For a decorated resolver whose parent type appears in a declared GraphQL list, the checker follows the parent key through up to three project service calls. The key must reach a recognized database or HTTP client call. Review batching across those parents and keep the lookup's filters and authorization checks.

This rule is hidden by default except when Loadwise confirms the following behavior. A field on a declared GraphQL list calls a service that awaits Prisma findMany with the parent key before doing other work. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "graphql-n-plus-one-resolver": "off" }
}
```
