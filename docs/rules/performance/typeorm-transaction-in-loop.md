---
id: typeorm-transaction-in-loop
title: typeorm-transaction-in-loop
description: "A loop calls a helper that starts one TypeORM transaction per item."
checker: performance
group: "ORM and query integrity checks"
impact: high
fixable: manual
related: [drizzle-query-in-loop, orm-query-in-loop, orm-count-materialization, typeorm-existence-materialization, typeorm-wide-projection]
---

## What it flags

`orm-query-in-loop`, `drizzle-query-in-loop` and `orm-count-materialization` preserve the distinction between building a lazy statement and executing it. Counts with pagination, grouping, joins, hooks or scopes need particular care. TypeORM checks also identify entity reads used only for existence (`typeorm-existence-materialization`), unused wide columns in a direct DTO projection (`typeorm-wide-projection`), and a loop calling a local private helper that starts a transaction (`typeorm-transaction-in-loop`). Before changing a projection or an existence check, verify entity-load side effects. For per-row transactions, check rollback, ordering and error reporting before batching. The adapters recognize specific typed APIs. Custom methods with the same name, raw queries and wrappers often have different semantics.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example from the editor

```typescript
for (const batch of batches) {
  await dataSource.transaction(manager => writeBatch(manager, batch));
}
```

Consider bounded batch writes only if ordering, per-row failures and rollback behavior can be preserved.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "typeorm-transaction-in-loop": "off" }
}
```
