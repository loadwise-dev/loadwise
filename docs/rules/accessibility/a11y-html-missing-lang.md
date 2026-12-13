---
id: a11y-html-missing-lang
title: a11y-html-missing-lang
description: "The html element has no lang attribute, so screen readers guess the pronunciation."
checker: accessibility
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

The html element has no lang attribute, so screen readers guess the pronunciation.

A plain `.html` file under a test directory or a fixture path is reported as contextual, because it may never be served to users.

Flagged:

```html
<html>
```

Not flagged:

```html
<html lang="en">
```

## How to review or fix

Review which language the page is written in and set `lang` to it.

When a static HTML document already declares a single valid `xml:lang`, a review edit can copy that value into the missing `lang` attribute.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-html-missing-lang": "off" }
}
```
