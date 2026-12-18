---
id: vue-index-as-key
title: vue-index-as-key
description: "A v-for is keyed by its index, so form input, bound values and transitions stay with the position when items move."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A `v-for` in a `.vue` template keyed by its index, such as `<li v-for="(todo, index) in todos" :key="index">`, whose row holds state the DOM keeps per row: a form control (`<input>`, `<select>`, `<textarea>`) or a `v-model` on any element or component inside the row, a `<transition>` or `<keep-alive>`, or any row of a `<transition-group>`. An index key ties each row to its position, so when items are inserted, removed or reordered Vue patches the rows in place and typed text, focus, bound state and transitions stay with the position. See the [Vue guide on `key`](https://vuejs.org/guide/essentials/list.html#maintaining-state-with-key).

With two aliases over an object literal, the second is a stable property name. For a variable source, the second alias is read as an index when its name says so (`i`, `j`, `idx`, `index`, `rowIndex`). The third alias of `(value, key, index)` is always the index.

Not reported: rows with only plain elements, text and components without `v-model` (most components rendered in lists are presentational), loops over a literal array or a number range (`n in 10`), loops whose item is named as unused (`(_, index) in urls`), a `v-model` on state indexed by the position itself (`v-model="openTabs[index]"`), keys derived from the index such as `` `row-${index}` ``, and keys on a `<template v-for>`.

The number-range exemption also covers a local `<script setup>` constant initialized with an integer literal. An enclosing loop or slot binding with the same name prevents that exemption.

A binding rooted in the row item, such as `v-model="todo.fields[index]"`, still follows the item.

Only native controls supply form state by tag name. In a `v-pre` subtree, native controls still qualify, while directives and Vue built-in components are treated as literal markup.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Key the row by a stable identifier from the item: `:key="todo.id"`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vue-index-as-key": "off" }
}
```
