---
section: Fixed
---

- `a11y-input-missing-autocomplete` now reports controlled personal-data inputs: a computed `value` with an `onChange` or `onInput` handler (Vue `@input`, Svelte `on:input`), Vue `v-model` and Svelte `bind:value`. A non-blank literal `value` or `defaultValue`, a computed `defaultValue`, or a computed `value` without a change handler still counts as existing data and is not reported.
- `a11y-html-missing-lang` now marks any plain `.html` file under a test or fixture folder as an HTML fixture for tests, instead of requiring both folders or a specific spreadsheet export shape.
- Plain `.html` files larger than 1 MiB are now skipped with a coverage note, as Astro, Vue, Svelte and Jinja templates already were, instead of being read in full.
