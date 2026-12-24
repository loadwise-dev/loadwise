---
id: a11y-missing-form-label
title: a11y-missing-form-label
description: "A form control has no label, so screen readers announce it without its purpose."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A form control has no label, so screen readers announce it without its purpose.

A blank `aria-label`, `title` or `aria-labelledby` does not count as a label. In a complete HTML document, neither does an `aria-labelledby` whose IDs are all missing from the document; one matching ID is enough. A computed value still counts as a possible label.

In every template dialect, a control is skipped when it has its own `hidden` attribute or when a literal inline `display: none` on it or an ancestor hides it, including a JSX `style={{ display: 'none' }}` object whose keys and values are all literal. When the file holds a `<style>` element or a stylesheet link, only an inline declaration marked `!important` counts.

An element that a class takes off the page is skipped: a `hidden` or `d-none` utility with no class that shows it again, or a CSS-module class whose only rule is `display: none`. Plain and server-rendered HTML pages are read as written, because scripts often remove such classes.

A decoy field for bots or password managers that is out of the tab order is only shown with `--all-findings`.

A control whose only label is a placeholder is reported with its own message, because the placeholder disappears while the user types.

## How to review or fix

In a complete static HTML page, a hidden ancestor or an ancestor with an effective inline `display: none` can take a control out of reach. An ancestor with only `aria-hidden="true"` can still leave a control in the Tab order. Check its label and keyboard focus together.

Review how the control is named: a wrapping `<label>`, a `<label for>` matching its id, or aria-label. A placeholder is not a label.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-missing-form-label": "off" }
}
```
