---
section: Fixed
---

- `loadwise a11y` now checks Angular `*.component.html` templates that contain `{{ }}` interpolations; before, such templates were treated as server templates and six rules skipped them.
- `loadwise a11y` now reads JSX in `.js`, `.mjs` and `.cjs` files, such as Create React App components.
- Accessibility rules now treat an input, image or iframe as hidden when its own `hidden` attribute, its own inline `display: none`, or an ancestor's inline `display: none` hides it, in JSX `style={{ display: 'none' }}` objects and every template dialect. `!important` is required only when the same document has a `<style>` element or stylesheet link.
- `a11y-button-missing-type` no longer reports a button whose click handler always prevents the default action: `event.preventDefault()` called before any `return`, branch or `await` (other statements may come first), Vue `@click.prevent` with no key or system modifier such as `.ctrl` or `.exact` written before `.prevent`, Svelte `on:click|preventDefault`, or an Angular or Vue handler beginning with `$event.preventDefault()`.
- `a11y-button-missing-name` now reports nameless buttons inside Vue `v-if`, Angular `*ngIf` and Svelte `{#if}` / `{#each}` markup, as it already did for JSX branches and list items, and reports icon-only buttons in `.astro` files.
- `a11y-heading-level-skipped` no longer compares the branches of an Angular `@switch` / `@if` block, and a Svelte `{:else}` no longer turns the rule off for the whole file.
- `a11y-html-invalid-lang` now reports a primary language subtag of 4 to 8 letters, such as `lang="english"`.
- `a11y-invalid-aria` accepts the ARIA 1.3 `image` role (which `a11y-svg-image-missing-name` reads like `img`), stops suggesting unrelated short roles (`text` is no longer told to use `term`), and suggests the landmark role for an element name typed as a role, such as `navigation` for `role="nav"`.
- `a11y-clickable-non-interactive` no longer reports a plain HTML `onclick` handler that is empty or only stops propagation.
- `a11y-missing-form-label` now says that a placeholder is a field's only label, instead of saying screen readers announce nothing, when the field has a placeholder.
