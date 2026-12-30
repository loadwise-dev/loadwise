---
id: a11y-invalid-aria
title: a11y-invalid-aria
description: "An ARIA attribute or role is misspelled or invalid, so assistive technology ignores it."
checker: accessibility
group: "Rules"
impact: high
fixable: inline
---

## What it flags

An ARIA attribute or role is misspelled or invalid, so assistive technology ignores it.

`role="text"` around child elements or a computed value such as `{label}` is only shown with `--all-findings`, because Safari and VoiceOver use it to read split text as one phrase. The warning remains active when the element also supplies a nonempty or computed `aria-label`. Check that the chosen role supports an accessible name.

## How to review or fix

Review the misspelled ARIA attribute or role against the WAI-ARIA names and use the suggested one.

Loadwise offers a reviewable edit for an ARIA attribute name or a single quoted role on a built-in JSX element when there is one closest valid name. Attribute edits preserve quoted values, expressions and boolean shorthand. Role matching ignores case and requires a single inserted, deleted, or substituted character. The edit uses the canonical lowercase role. Role fallback lists, spreads, duplicate attributes, and competing names need manual review. Verify that the existing value fits the suggested attribute or that the role matches the element's behavior.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-invalid-aria": "off" }
}
```
