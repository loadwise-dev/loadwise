---
id: a11y-link-text-not-descriptive
title: a11y-link-text-not-descriptive
description: "A link says only \"click here\" or \"read more\", so it means nothing out of context."
checker: accessibility
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A link's whole text is generic, so it means nothing out of context: "click here", "click", "tap here", "here", "read more", "more", "link" or "this link". "Learn more" and "more info" are not reported.

## How to review or fix

Review where the link goes and rewrite its text to name the destination, or add an `aria-label`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-link-text-not-descriptive": "off" }
}
```
