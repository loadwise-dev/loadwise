---
id: a11y-svg-image-missing-name
title: a11y-svg-image-missing-name
description: "A visible SVG exposed as an image has no accessible name."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A visible SVG explicitly declares `role="img"` and has no direct title or accessible label. A nonblank `title` attribute counts as a name, as it does in axe-core.

When the SVG is inside a link, button or other control that has its own accessible name, from a label or from text beside the SVG, the finding is only shown with `--all-findings`, because assistive technology announces that name.

## How to review or fix

Provide a meaningful direct title, explicit ARIA label, or reference to a uniquely identified label. A direct `<title>` child or `aria-label` is more reliable across screen readers than a `title` attribute.

If an icon repeats the text of a link or button, remove `role="img"` and set `aria-hidden="true"` on the decorative SVG. Keep the text visible to assistive technology. Adjacent text alone does not name an SVG that still has the image role.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-svg-image-missing-name": "off" }
}
```
