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

A locally owned Go `database/sql` iterator whose loop returns before all rows are read. The rule targets a direct success return with no visible Close first.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check the query error, then defer `rows.Close()` so early returns also release the iterator.
