---
id: pg-transaction-on-pool
title: pg-transaction-on-pool
description: "A transaction statement is sent to a pool, so its statements can run on different connections."
checker: reliability
group: "Source rules"
impact: critical
fixable: inline
---

## What it flags

Each call to `pool.query()` can use a different PostgreSQL connection. Sending `BEGIN`, the writes and `COMMIT` to the pool can leave the writes outside the intended transaction.

Loadwise 0.14.0 can report both `BEGIN` and `COMMIT` for one transaction. If they propose the same edit, review and apply it once.

The development build groups statements that share a proposed edit and reports the first active one in the selected lines. A review limited to a changed `COMMIT` still reports it. Selecting a finding by ID preserves that statement. Separate transactions and statements without a shared edit remain separate findings.

If saved agent reviews cover every statement, `--all-findings` shows one contextual finding for the repair. This rule does not accept inline review comments or editor dismissals.

## How to review or fix

Check out one client with `await pool.connect()`. Run every query, including `BEGIN`, `COMMIT` and any `ROLLBACK`, on that client. Release it in `finally`. Check that helpers called during the transaction also use the checked-out client.

Review the entire transaction before applying an edit. In the development build, Loadwise withholds the edit when it detects a local helper or alias that would still use the pool. Awaiting `pool.end()` while holding a client can prevent the transaction from ever releasing it.

For an existing rollback handler, the development build requires a `try` that starts with `BEGIN` and ends with `COMMIT`, followed by a `catch` that rolls back and rethrows the original error, with no `finally`. Checkout happens before that `try`. If checkout fails, its handlers cannot run. Preserve any additional cleanup or recovery when rewriting by hand.

After upgrading, rescan before using a saved finding ID.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "pg-transaction-on-pool": "off" }
}
```
