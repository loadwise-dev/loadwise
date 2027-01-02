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

The default check looks for a directly supplied async function or a local async `const` used to filter a fresh array literal or the awaited result of `Promise.all`. Reused arrays and discarded filter results stay available for review with `--all-findings`.

This rule is hidden by default except when Loadwise confirms the following behavior. A native array filter uses an async predicate, so every visited element passes because the returned promise is truthy. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Choose how and when to await each result. For example, a sequential loop can preserve a predicate's short-circuit behavior.
