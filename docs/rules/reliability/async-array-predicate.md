---
id: async-array-predicate
title: async-array-predicate
description: "A native synchronous array predicate definitely returns a promise."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

`filter`, `some`, `every`, `find`, `findIndex`, `findLast` and `findLastIndex` test the result of each native array predicate immediately. A promise is truthy even if the operation later fulfills with `false`. Without `strictNullChecks` an optional promise field reads as always present, so only async function predicates are reported there.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Choose how and when to await each result. For example, a sequential loop can preserve a predicate's short-circuit behavior.
