---
id: svelte-index-as-key
title: svelte-index-as-key
description: "A Svelte each block is keyed by its index, so form input, bound values and transitions stay with the position."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A `{#each}` block in a `.svelte` file keyed by its own index, such as `{#each todos as todo, i (i)}`, whose rows hold state the DOM keeps per row: a form control, a two-way binding of user input, or a `transition:`, `in:` or `out:` directive (the same evidence as [`svelte-each-missing-key`](/rules/performance/svelte-each-missing-key)). A key equal to the position is the same as no key: when items are inserted, removed or reordered, Svelte keeps each row's typed text, focus, bound state and transitions at the position, so they now belong to a different item.

Rows without such state, blocks over a literal array or a range, and blocks whose item is named as unused (`{#each urls as _, i (i)}`, where the index is the only identity) are not reported. Only a key that is exactly the index name counts; a key such as ``(`${i}-${todo.id}`)`` is not reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Key the block by a stable identifier from the item, such as `(todo.id)`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "svelte-index-as-key": "off" }
}
```
