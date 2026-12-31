---
id: api-removed-operation
title: api-removed-operation
description: "An OpenAPI operation or a GraphQL Query, Mutation or Subscription field was removed."
checker: reliability
group: "API contract safety"
impact: critical
fixable: manual
---

## What it flags

An OpenAPI path and method, or a GraphQL `Query`, `Mutation` or `Subscription` field, that no longer exists. In OpenAPI 3.2, the methods under `additionalOperations` count too.

Deleting a contract file removes everything it declares. A renamed file is compared with its new version, so a rename that keeps the content is not flagged. Deleted test fixtures and files that Git now ignores are skipped.

Run `loadwise rel contracts --changed-since <git-ref>` to check for this.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "api-removed-operation": "off" }
}
```
