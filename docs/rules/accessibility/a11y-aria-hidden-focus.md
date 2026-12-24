---
id: a11y-aria-hidden-focus
title: a11y-aria-hidden-focus
description: "A control in the Tab order is hidden from assistive technology by aria-hidden."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A native keyboard control or a normally non-interactive element with a static nonnegative tabindex has `aria-hidden="true"` on itself or an ancestor. For example, a button inside `<div aria-hidden="true">` still receives Tab focus, but a screen reader cannot announce it.

An element that a class takes off the page is skipped: a `hidden` or `d-none` utility with no class that shows it again, or a CSS-module class whose only rule is `display: none`. Plain and server-rendered HTML pages are read as written, because scripts often remove such classes.

A closed Bootstrap or MicroModal dialog, and a container that a script in the same file shows by updating its `aria-hidden`, are only shown with `--all-findings`. So is a focus guard without content whose focus handler moves focus on. An element whose `css` or `sx` object sets `display: 'none'` is skipped.

The finding is shown by default only when the markup shows that the control is on the screen while `aria-hidden` is set. When a stylesheet, a class or a script may take it off the page, and for a form field that usually stands behind another control, the finding is only shown with `--all-findings`.

## How to review or fix

For an active control, expose it to assistive technology. For a region that should be inactive, prevent keyboard interaction as well, for example with `inert`. Review the intended interaction before changing focus behavior.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-aria-hidden-focus": "off" }
}
```
