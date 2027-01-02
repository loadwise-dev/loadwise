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

This rule is hidden by default except when Loadwise confirms the following behavior. This turns escaping off for a template engine that renders this server's web pages, so a value in a page can run as script. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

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
