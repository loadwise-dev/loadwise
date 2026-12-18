---
id: knex-scope-unverified
title: knex-scope-unverified
description: "A Knex query lacks the row scope required by the declared policy."
checker: security
group: "Rules"
impact: high
fixable: none
---

## What it flags

An awaited, returned or `then`-chained Knex query on a table named in `knexScopes` (from `db('invoice')`, `db('invoice as i')`, `db({ i: 'invoice' })` or `.from`/`.table`/`.into`) must pin the configured column to the scalar returned by the trusted helper. The final table selection determines which policy applies. A literal alias map can name multiple tables. When it does, each configured scope must name its table alias explicitly. Use a schema-qualified policy key such as `billing.invoice` for an explicitly selected schema. With `.withSchema()`, the last schema applies to the base table and joins retain the schema in effect when they were added. A known joined table needs its own qualified scope predicate. A missing or unreadable schema makes fallback matches to schema-specific policy keys contextual. An unscoped base table remains an ordinary finding when unrelated joins or OR conditions appear in the same query. The checker reports supported literal raw JOIN targets contextually. Inline Knex subqueries used as join targets, including builders in literal alias maps, are checked for their own table and join scope. Missing evidence remains contextual because the outer join can constrain the returned rows. Dynamic and raw base table selections are skipped.

- `where`/`andWhere` with `{ organization_id: value }`, `('organization_id', value)` or `('organization_id', '=', value)` proves the scope; the column may be qualified by the table or its alias. Other `where*` steps are ANDed and do not break it.
- `update` may not move the row to another scope, each `insert` row must set the column from the helper, and `truncate` always reports.
- `insert(...).onConflict(...).merge(...)` requires review even when the inserted row is scoped. Verify that a conflicting row belongs to the same tenant and the merge preserves that scope.
- When an otherwise verified scope is combined with `orWhere*`, a union, a join, `clear*`, `modify` or a composed builder, the finding is contextual. Known static join targets without a verified scope produce ordinary findings unless the join condition or selected schema needs contextual review.

A builder stored in a `const` and awaited or returned later in the same block is checked through its statement-level `where` calls, and its findings are contextual. A `where` inside a condition does not prove the scope. `knex.raw` SQL is not checked.

When a quoted value contains a backslash before a single quote, raw clauses are checked under both ordinary PostgreSQL string quoting and backslash-escaping quoting. When either interpretation exposes a disjunction after a verified scope, the finding is contextual. A base query without a verified scope still produces an ordinary finding. Raw checks also consider PostgreSQL JSON path operators and executable MySQL versioned comments.

Literal raw join and APPLY targets may include a parenthesized joined-table group or a derived SELECT, and names bound by a `WITH` list in that raw SQL are not treated as physical tables. Known sources inside these groups produce contextual findings. Function arguments and unrelated raw expressions are outside this table-target check.

Contextual findings are excluded from the default security exit status. Use `--all-findings` to include them in the report and apply the configured failure threshold.

The checker inspects readable inline join builders and union branches, including single fluent builder callbacks, simple conditionals, and unexported single-use local builder bindings. Query builders that escape or are modified separately require their own review.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

```json
{
  "performance": {
    "knexScopes": {
      "invoice": { "field": "organization_id", "from": "@app/auth", "export": "requireOrg" }
    }
  }
}
```

With this policy, `await db('invoice').where({ organization_id: requireOrg() })` verifies the row scope when types are available and strict null checks are enabled. The check assumes the helper authenticates the caller.
