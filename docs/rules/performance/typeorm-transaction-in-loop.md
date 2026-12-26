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

A loop that calls, once per item, a private method of the same class that opens a transaction.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example from the editor

### Flagged example

```typescript
class BatchImporter {
  constructor(private readonly dataSource: DataSource) {}

  async saveAll(batches: Batch[]) {
    for (const batch of batches) {
      await this.saveBatch(batch);
    }
  }

  private async saveBatch(batch: Batch) {
    await this.dataSource.transaction((manager) => writeBatch(manager, batch));
  }
}
```

### Possible rewrite

```typescript
class BatchImporter {
  constructor(private readonly dataSource: DataSource) {}
  saveAll(batches: Batch[]) {
    return this.dataSource.transaction((manager) => writeBatches(manager, batches));
  }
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
