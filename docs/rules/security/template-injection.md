---
id: template-injection
title: template-injection
description: "Request data is interpreted as template source rather than a template value."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

Request data is the template text of `ejs`, `pug`, `handlebars`, `nunjucks`, `mustache`, lodash or underscore `template`, doT (`template`, `compile`), eta (`renderString`, `renderStringAsync`, `compile`) or liquidjs (`parse`, `parseAndRender`, `parseAndRenderSync`). Instance methods count when the receiver's type comes from the package, as in `new Eta().renderString(text)` or `new Liquid().parseAndRender(text)`.

Liquid templates cannot run JavaScript, but a caller-written one can read every value in scope and loop without bound, so liquidjs is reported too.

Not covered: eta's `render` and liquidjs's `renderFile`, which take a template name rather than template text (eta 1 and 2 `render` took text, but the two versions cannot be told apart), and Hogan.js.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "template-injection": "off" }
}
```
