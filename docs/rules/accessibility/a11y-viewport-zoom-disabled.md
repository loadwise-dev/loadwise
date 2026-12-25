---
id: a11y-viewport-zoom-disabled
title: a11y-viewport-zoom-disabled
description: "The viewport meta tag disables zoom, so people with low vision cannot enlarge the page."
checker: accessibility
group: "Rules"
impact: high
fixable: inline
---

## What it flags

The viewport meta tag sets `user-scalable=no` or `0`, or a `maximum-scale` below 2, so people with low vision cannot enlarge the page.

## How to review or fix

Review whether the zoom limit is needed. Remove `user-scalable=no` and keep maximum-scale at 2 or more.

Loadwise can preview removing a single `user-scalable=no` or `user-scalable=0` directive from a quoted, comma-separated viewport value in plain HTML. The preview preserves the other directives and requires you to select that finding before applying it. Viewports with a `maximum-scale` directive or ambiguous markup stay manual.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-viewport-zoom-disabled": "off" }
}
```
