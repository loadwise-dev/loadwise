---
id: a11y-data-table-missing-headers
title: a11y-data-table-missing-headers
description: "A named rectangular data table has no header cells."
checker: accessibility
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A static HTML table has a nonblank caption or explicit label, at least two rows and columns, and no header cells or header roles. Tables with inline styles, or with a form control in every cell, are not reported, because Loadwise cannot tell whether they show data.

## How to review or fix

Review which cells describe rows or columns. Mark them as headers and associate them with the data.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-data-table-missing-headers": "off" }
}
```
