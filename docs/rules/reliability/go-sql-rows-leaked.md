---
id: go-sql-rows-leaked
title: go-sql-rows-leaked
description: "A Go database/sql Rows iterator exits successfully before exhaustion without closing."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
related: [go-defer-before-error-check, go-sql-rows-unchecked-err]
---

## What it flags

Reports a function that takes a `*sql.DB`, `*sql.Tx` or `*sql.Conn` parameter, calls `Query` or `QueryContext` on it, checks the error, then ends the loop body with a direct return of a value and a nil error. The loop can scan a row before returning. Other uses of the iterator in the loop, including closing it or transferring ownership, suppress the finding. The rule skips databases kept in struct fields.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check the query error, then defer `rows.Close()` so early returns also release the iterator.
