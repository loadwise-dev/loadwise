---
id: svelte-each-missing-key
title: svelte-each-missing-key
description: "A Svelte each block has no key, so form input, bound values and transitions stay with the position when items move."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A `{#each}` block in a `.svelte` file without a `(key)`, such as `{#each todos as todo}`, whose rows hold state the DOM keeps per row: a form control (`<input>`, `<select>`, `<textarea>`), a two-way binding of user input (`bind:value`, `bind:checked`, `bind:group`, `bind:files`, `bind:open`, the `contenteditable` bindings `bind:textContent`, `bind:innerHTML` and `bind:innerText`, or any `bind:` prop of a component), or an element with a `transition:`, `in:` or `out:` directive. Svelte updates an unkeyed block in place, so when an item is inserted, removed or reordered, each row's typed text, focus, bound component state and outgoing transition stay with the position and now belong to a different item. See [keyed each blocks](https://svelte.dev/docs/svelte/each).

Component names such as `<Input>` need their own state evidence. Directives count only when written as attributes.

Not reported:

- rows with only plain elements, text and components without `bind:` props: most components rendered in lists are presentational, so a component alone is not evidence of row state;
- blocks over a literal array such as `{#each ['a', 'b'] as tab}` or a range such as `{#each { length: 3 } as _, i}`;
- blocks whose item is named as unused (`_`), which have no item identity to key by;
- blocks without an `as` alias, and the content of the `{:else}` branch;
- `bind:this` and dimension bindings such as `bind:clientWidth`.

`animate:` is left out because Svelte refuses to compile it in an unkeyed block.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Key the block by a stable identifier from the item: `{#each todos as todo (todo.id)}`. If the list never changes order or length while the component is mounted, the finding can be dismissed.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "svelte-each-missing-key": "off" }
}
```
