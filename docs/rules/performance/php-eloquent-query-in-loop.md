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

## How to review or fix

Consider a batched query for independent keys after checking ordering, missing results and authorization or visibility filters.
