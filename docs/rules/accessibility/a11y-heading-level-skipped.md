---
id: a11y-heading-level-skipped
title: a11y-heading-level-skipped
description: "A heading jumps more than one level down, which leaves a gap in the page outline."
checker: accessibility
group: "Rules"
impact: low
fixable: manual
---

## What it flags

A heading jumps more than one level down, which leaves a gap in the page outline.

Use `--all-findings` to inspect the heading jump in TypeDoc's generated type declaration block. Change the documentation theme to fix it. Other heading gaps on the same page still appear by default.

## How to review or fix

Review the outline and use the next heading level, styling it with CSS as needed.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-heading-level-skipped": "off" }
}
```
