---
id: vue-v-if-with-v-for
title: vue-v-if-with-v-for
description: "A v-if on the same element as v-for filters by the loop variable, re-checking every item each render instead of using a computed list."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

An element in a `.vue` template that has both `v-for` and a `v-if` reading the loop variable, such as `<li v-for="order in orders" v-if="order.paid">`. Vue 2 evaluates the `v-if` for every item of the whole list on every render; Vue 3 evaluates it before the loop, where the loop variable does not exist. See the [Vue style guide](https://vuejs.org/style-guide/rules-essential.html#avoid-v-if-with-v-for).

A `v-if` that reads only component state, such as `v-if="showOrders"`, is not reported, nor is `v-show` or a `v-if` on an inner element or a wrapping `<template>`. Names that only appear in a destructuring default (`fallback` in `({ id = fallback }) in rows`) or as the parameter of a callback inside the `v-if` (`others.some(item => item.active)`) do not count as reads of the loop variable, and neither does an object key such as `item` in `accept({ item: true })`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Loop over a `computed` list that is already filtered. To hide the whole list, move the `v-if` to a wrapping element or `<template>`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vue-v-if-with-v-for": "off" }
}
```
