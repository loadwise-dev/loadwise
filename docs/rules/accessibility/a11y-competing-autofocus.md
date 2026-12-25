---
id: a11y-competing-autofocus
title: a11y-competing-autofocus
description: "More than one visible control requests autofocus in the same static document scope."
checker: accessibility
group: "Rules"
impact: low
fixable: manual
---

## What it flags

At least two visible native form controls request autofocus in one complete static HTML document or open dialog. An open dialog has its own focus scope. Closed dialogs, initially hidden popovers and subtrees with uncertain rendering are outside the check. Scripts, stylesheets and unresolved template markers can change the initial state, so the rule defers those documents.

Findings of this rule are shown only with `--all-findings`.

## How to review or fix

Run `loadwise a11y --all-findings` and check which control should receive focus when the page or dialog opens. Keep autofocus on the intended control when it helps the user start the task. The rule points to the first two controls in each affected scope.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-competing-autofocus": "off" }
}
```
