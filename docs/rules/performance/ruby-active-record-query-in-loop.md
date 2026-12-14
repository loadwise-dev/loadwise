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

## How to review or fix

Consider loading independent keys together if the query preserves the expected ordering, missing records and authorization scopes.
