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
