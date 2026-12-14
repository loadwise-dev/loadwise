---
id: a11y-nested-interactive
title: a11y-nested-interactive
description: "Nested buttons or links make focus and activation ambiguous."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A native button or link contains another button or link. The rule checks links with a literal destination.

## How to review or fix

Identify the two actions and give each its own control. The finding marks the inner element and includes the enclosing control’s location.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-nested-interactive": "off" }
}
```
