---
id: a11y-input-missing-autocomplete
title: a11y-input-missing-autocomplete
description: "An input for personal data has no autocomplete, so browsers cannot fill it in for people who find typing hard."
checker: accessibility
group: "Rules"
impact: low
fixable: inline
---

## What it flags

An input for personal data has no autocomplete, so browsers cannot fill it in for people who find typing hard.

An input that already holds data, such as a field in a settings or admin form, is not reported. A literal `value`, a `defaultValue`, or a computed `value` without a change handler counts as existing data. A computed `value` paired with an `onChange` or `onInput` handler, a Vue `v-model` or a Svelte `bind:value` is form state that starts empty, so the input is still checked. A two-way binding to a member of a `config` or `settings` object edits a stored setting and is not reported.

A field that appears to ask about somebody else is only shown with `--all-findings`: its path, form, label or title names another person or thing, such as a team member, an invitation, a device or a mail server. Sign-in, registration, checkout, first-run setup and the visitor's own profile or account pages are still reported, and so is a field with no sign either way. A field that the component fills from a stored record is treated the same way unless the code names the record as the visitor's own.

A field is shown by default only when something near it says that it asks for the visitor's own details, such as a sign-in, registration, checkout, contact or profile form.

## How to review or fix

Loadwise can preview an email token only in a very plain static HTML or JSX file: one `<input type="email" name="email" aria-label="Email">`, with no other text suggesting that the address is someone else's. A `<label>` element is not enough for the preview. Verify that the field collects the current user's own address before applying the fix by ID. In the editor, choose **Review fix** to see the ownership check and confirm the edit. Bulk runs keep this edit pending review. Existing tokens and input values are preserved.

Review what the field collects and add the matching `autocomplete` token, such as `email`, `tel` or `postal-code`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-input-missing-autocomplete": "off" }
}
```
