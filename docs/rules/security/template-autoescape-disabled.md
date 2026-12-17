---
id: template-autoescape-disabled
title: template-autoescape-disabled
description: "A template engine is configured to render values without HTML escaping."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

- `swig.setDefaults`, `nunjucks.configure` or `new nunjucks.Environment` sets `autoescape: false`.
- Handlebars `compile`/`precompile` sets `noEscape: true`, or express-handlebars (`engine`, `create`, the default export or `new ExpressHandlebars`) sets `compilerOptions: { noEscape: true }`.
- eta's `new Eta` or `configure` sets `autoEscape: false`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Contextual findings

These shapes are also how an engine renders plain text (emails, config files, generated code), so they are left out of the default report and shown with `--all-findings`:

- ejs `render`, `compile` or `renderFile` given an `escape` or `escapeFunction` that returns its input unchanged, such as `(text) => text`.
- `Mustache.escape` assigned a function that returns its input unchanged.
- `new Liquid()` from liquidjs without `outputEscape`, or with an `outputEscape` function that returns its input unchanged. liquidjs escapes nothing by default. Options are read from an object literal or a `const` holding one; options that cannot be resolved to such a literal, or that spread other options in, are not reported.

Not flagged: pug, which has no global switch (`!=` and `!{}` mark raw output one value at a time), and escape functions that do any work on the text.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "template-autoescape-disabled": "off" }
}
```
