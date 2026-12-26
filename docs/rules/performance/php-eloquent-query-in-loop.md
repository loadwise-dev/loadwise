---
id: php-eloquent-query-in-loop
title: php-eloquent-query-in-loop
description: "An Eloquent key lookup runs for each PHP foreach item."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

The standalone `loadwise perf polyglot` command detects a static Eloquent model lookup using the current `foreach` key or value. It recognizes classes that visibly extend the Eloquent base class and assumes imports from Laravel's conventional `App\Models` namespace are models. Both forms support aliases.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider a batched query for independent keys after checking ordering, missing results and authorization or visibility filters.
