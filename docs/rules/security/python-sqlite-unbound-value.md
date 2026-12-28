---
id: python-sqlite-unbound-value
title: python-sqlite-unbound-value
description: "A Python sqlite3 query inserts a value into SQL text instead of binding it."
checker: security
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A call inside a Python function body passes an f-string with a variable in a direct SQL value position to a locally identified `sqlite3` connection or cursor. The rule covers simple WHERE equalities, UPDATE assignments, and the first value of an INSERT row when the surrounding template makes the position clear. This finding identifies query composition for review. It does not establish where the value originated.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Pass a SQL placeholder and bind the value separately. [Python sqlite3 parameter binding](https://docs.python.org/3/library/sqlite3.html#how-to-use-placeholders-to-bind-values-in-sql-queries)
