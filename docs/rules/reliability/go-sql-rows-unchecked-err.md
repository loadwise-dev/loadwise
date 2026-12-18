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

A function returns success immediately after a Go `database/sql` loop reaches the end. `Rows.Next()` can return false after an iteration error, leaving partial results.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check or return `rows.Err()` after the loop. Closing the iterator does not check the iteration result.
