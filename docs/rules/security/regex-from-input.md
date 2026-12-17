---
id: regex-from-input
title: regex-from-input
description: "Request input supplies a regular expression pattern without recognized escaping."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

Request text becomes a regular expression through `RegExp`, `match`/`matchAll`/`search` on a string, or a `$regex` operand, without escaping.

Escaping is recognized from `RegExp.escape`, a `.replace`/`.replaceAll` that escapes every regex metacharacter with the JavaScript string `'\\$&'` (a backslash before each match), and library escapes: the `escape-string-regexp` default export, `lodash.escaperegexp`, `escapeRegExp` from `lodash`, `lodash-es` and `es-toolkit`. A value returned by a package function is not traced, so these library calls stay silent; a local function with the same name is followed into its body.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "regex-from-input": "off" }
}
```
