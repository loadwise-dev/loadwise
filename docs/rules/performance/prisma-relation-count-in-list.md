---
id: prisma-relation-count-in-list
title: prisma-relation-count-in-list
description: "A paged Prisma findMany selects a relation _count that may require processing rows beyond the page."
checker: performance
group: "ORM and query integrity checks"
impact: medium
fixable: inline
---

## What it flags

A paged `findMany` selects `_count` for one or more relations. The `take` option limits the number of parent records returned. How many related rows the database processes depends on the generated SQL and execution plan.

The development build hides this finding when a literal `take: 1` or `take: -1` limits the page to one parent or when it recognizes an equality filter covering a compound unique key. These cases can still appear with `--all-findings`.

This rule is hidden by default except when Loadwise confirms the following behavior. This paged findMany selects relation counts. The database may aggregate related rows for records outside the page. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check the generated SQL and execution plan before rewriting the query. If the database spends substantial time counting rows for parents outside the page, compare that cost with fetching the page first and grouping related rows by foreign key for just those parent IDs.

Preserve each relation's filters. For example, a count of completed orders must still exclude pending orders. Merge the counts into the original page order and use zero for parents with no matching group.

The proposed rewrite can add a key to the selected fields and issue one `groupBy` per relation. For a page read in a batch transaction, those extra queries run **outside** the batch. Review the returned fields and transaction boundary before applying the edit. Concurrent updates can change counts between reads. If the counts must agree with the page, use a transaction and isolation level that give both reads the same snapshot.

Check how the database compares keys. A JavaScript `Map` treats differently cased strings as distinct even when the database matches them. The development build withholds the edit when it recognizes a Prisma `Citext` native type on either key. Other case-insensitive collations still need manual review.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-relation-count-in-list": "off" }
}
```
