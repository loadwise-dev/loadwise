---
id: ruby-active-record-query-in-loop
title: ruby-active-record-query-in-loop
description: "A Ruby loop performs one Active Record lookup per item."
checker: performance
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

The standalone `loadwise perf polyglot` command detects `find` and `find_by` calls using the loop variable in `each`, `map`, `flat_map` and `for` loops. It recognizes subclasses of `ActiveRecord::Base` and `ApplicationRecord`. Cross-file lookups require a top-level model in the same directory or the same Rails application's `app/models` directory, included in the scan.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Consider loading independent keys together if the query preserves the expected ordering, missing records and authorization scopes.
