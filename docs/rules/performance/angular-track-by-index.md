---
id: angular-track-by-index
title: angular-track-by-index
description: "An Angular @for block tracks rows by $index, so form input, bound values and animations stay with the position."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

An Angular `@for` block that tracks by `$index` (or a `let` alias of it), such as `@for (todo of todos; track $index)`, in an inline `template` or a `templateUrl` file, whose rows hold state the DOM keeps per row: a native form control (`<input>`, `<select>`, `<textarea>`), a `[(ngModel)]`, `formControlName` or `[formControl]` binding on any element or component, or an animation trigger (`[@fade]`). Tracking by position makes Angular reuse each row's view for whatever item now sits at that index, so typed text, focus, bound state and leave animations stay with the position when items are inserted, removed or reordered. See [control flow](https://angular.dev/guide/templates/control-flow).

Not reported: loops over a literal array such as `@for (tab of ['a', 'b']; track $index)`, rows with only plain elements, text and components without form bindings (most components rendered in lists are presentational), and commented-out blocks. A `*ngFor` `trackBy` function that returns the index is not checked yet.

Native control tags match their full name. Braces inside interpolation strings and quoted tag attributes do not close the loop.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Track a stable identifier from the item: `track todo.id`. `track $index` stays a fine choice for lists that never change order or length.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-track-by-index": "off" }
}
```
