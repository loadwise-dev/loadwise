---
id: a11y-aria-role-missing-checked
title: a11y-aria-role-missing-checked
description: "A custom checkbox, switch, or radio does not expose its checked state."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A non-native control explicitly declares the checkbox, switch, or radio role without exposing aria-checked. A real checkbox or radio input is not reported, because the browser already announces its state.

## How to review or fix

Expose the actual checked state with `aria-checked`, or use the corresponding native checkbox or radio input. An explicit false value passes.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-aria-role-missing-checked": "off" }
}
```
