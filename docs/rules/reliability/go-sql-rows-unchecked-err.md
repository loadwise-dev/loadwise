---
id: go-sql-rows-unchecked-err
title: go-sql-rows-unchecked-err
description: "A Go database/sql Rows loop returns success without checking an iteration error."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
related: [go-sql-rows-leaked]
---

## What it flags

A function reads all rows in a loop and then returns `result, nil` without calling `rows.Err()`. `Rows.Next()` can return false after an error, so the result may be incomplete.

The rule only checks a database passed in as a `*sql.DB`, `*sql.Tx` or `*sql.Conn` parameter. It skips loops with a `return`, `break` or `goto` inside, and rows that are handed to other code.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check or return `rows.Err()` after the loop. Closing the iterator does not check the iteration result.
