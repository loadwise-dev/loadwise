---
id: a11y-button-missing-type
title: a11y-button-missing-type
description: "A button associated with a form has a click handler but no explicit type, so clicking it can also submit the form."
checker: accessibility
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

An intrinsic `<button>` inside a form or with a `form` attribute is reported when it has an explicit click handler (such as `onClick`, `onclick` or Vue `@click`) and no `type`. Its default submit behavior can run alongside the handler. A written type that names no button type, such as `type=""` or a misspelled `type="buton"`, is reported too, because the browser treats it as `submit`; correct it by hand. The checker skips buttons with spread attributes or a static `disabled` attribute.

A statically disabled `<fieldset>` also disables its buttons, except those inside its first `<legend>` child. A computed disabled state or `aria-disabled="true"` alone does not rule out submission.

An explicit `form=""` disconnects the button from any surrounding form, so the checker skips it. A computed form ID may still identify a form.

A handler that always cancels the default action is not reported, because the button then never submits the form: an inline JSX handler whose `event.preventDefault()` call comes before any branch, return or `await`, Vue `.prevent`, Svelte `|preventDefault`, and an Angular or Vue inline handler with `$event.preventDefault()` as the first statement.

When the button calls a function of the page's script or of its Angular component class that always cancels the default action, the finding is only shown with `--all-findings`.

A finding is also only shown with `--all-findings` when the default type does no harm: the submit handler only cancels the submission, the click and the submit event get the same function from another file, which may cancel the click, or the button runs the main action of an Angular form and is its first submit button. When both events run the same function of this file without cancelling, one click runs it twice, and the finding says so. A secondary button such as Cancel or Edit is still reported, because pressing Enter in a field can activate it.

## How to review or fix

Review whether it should submit (`type="submit"`) or only run a click handler (`type="button"`).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-button-missing-type": "off" }
}
```
