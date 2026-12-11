---
id: a11y-iframe-missing-title
title: a11y-iframe-missing-title
description: "An iframe has no title, so screen readers cannot say what it contains."
checker: accessibility
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

An iframe has no title, so screen readers cannot say what it contains. Simple literal CSS on the iframe itself can exclude it when the style proves it is hidden. When the page may have its own styles or scripts, normal inline declarations are insufficient to prove hiding.

An iframe inside `<noscript>`, such as a tag manager's tracking frame, is skipped when its literal inline style sets `display: none` or `visibility: hidden` (or `collapse`), even without `!important` on a page with its own styles or scripts. Zero `width` and `height` alone do not hide it. A visible `<noscript>` fallback iframe without a title is still reported.

The JavaScript engine can also report an iframe with spread attributes when it can trace a rendering route to a closed schema that strips unrecognized keys and supplies no accessible name. The diagnostic includes related caller and schema locations. The native engine treats these spread attributes as unknown.

## How to review or fix

Review what the embedded content is and give the iframe a `title` that says so.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-iframe-missing-title": "off" }
}
```
