---
id: regex-from-input
title: regex-from-input
description: "Request input supplies a regular expression pattern without recognized escaping."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

Request text becomes a regular expression through `RegExp`, `match`/`matchAll`/`search` on a string, or a `$regex` operand, without escaping.

Escaping is recognized from `RegExp.escape`, a `.replace`/`.replaceAll` that escapes every regex metacharacter with the JavaScript string `'\\$&'` (a backslash before each match), and library escapes: the `escape-string-regexp` default export, `lodash.escaperegexp`, `escapeRegExp` from `lodash`, `lodash-es` and `es-toolkit`. A value returned by a package function is not traced, so these library calls stay silent; a local function with the same name is followed into its body.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "regex-from-input": "off" }
}
```
