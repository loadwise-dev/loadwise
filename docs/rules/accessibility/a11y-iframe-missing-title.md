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

An iframe has no title, so screen readers cannot say what it contains. In every template dialect, an iframe is skipped when it has its own `hidden` attribute, when a simple literal inline style on it sets `display: none` or `visibility: hidden` (or `collapse`), or when an ancestor's inline style sets `display: none`. When the file holds a `<style>` element or a stylesheet link, whose `!important` rules can override inline styles, only an inline declaration marked `!important` proves hiding and `hidden` alone does not. Scripts in the page do not change this.

An iframe inside `<noscript>`, such as a tag manager's tracking frame, is skipped when its literal inline style sets `display: none` or `visibility: hidden` (or `collapse`), even without `!important` on a page with its own stylesheet. Zero `width` and `height` alone do not hide it. A visible `<noscript>` fallback iframe without a title is still reported.

Other iframes are only shown with `--all-findings` when their own style hides them and nothing in the file shows them. This covers a JSX style object that sets `display: 'none'` next to computed values, and a literal `display: none` or `visibility: hidden` on a page with its own stylesheet. The finding stays visible when other code could reach the iframe, such as through an `id` or a passed-in `ref`, or when a script in the file changes styles.

Loadwise can also report an iframe with spread attributes when it can trace a rendering route to a closed schema that strips unrecognized keys and supplies no accessible name. The diagnostic includes related caller and schema locations.

## How to review or fix

Review what the embedded content is and give the iframe a `title` that says so.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-iframe-missing-title": "off" }
}
```
