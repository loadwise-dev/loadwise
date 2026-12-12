---
id: a11y-clickable-non-interactive
title: a11y-clickable-non-interactive
description: "A click handler sits on a non-interactive element without a role and keyboard support, so keyboard users cannot activate it."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A click handler sits on a non-interactive element without a role and keyboard support, so keyboard users cannot activate it.

## How to review or fix

Review whether a `<button>` or `<a>` can replace the element, or whether it needs a role, `tabIndex` and key handler. A static button role needs both keyboard focus and activation. Check for delegated handlers before making changes. Handlers that only stop propagation are accepted.

A call such as `event.stopPropagation(save())` also runs `save()`, so it still needs a keyboard equivalent. Use `--include-contextual` to review React wrappers that appear to clear the same visual state as a child control. Confirm that the child can perform the action from the keyboard.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-clickable-non-interactive": "off" }
}
```
