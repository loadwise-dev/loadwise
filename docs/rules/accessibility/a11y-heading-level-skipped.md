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

Use `--all-findings` to inspect heading gaps in TypeDoc's generated theme. Check the theme for generated headings and the source Markdown for headings you wrote.

## How to review or fix

Review the outline and use the next heading level, styling it with CSS as needed.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-heading-level-skipped": "off" }
}
```
