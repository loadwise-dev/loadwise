---
id: unguarded-boundary-access
title: unguarded-boundary-access
description: "A nested property is read from outside input or a lookup that can be missing, so absent data throws a TypeError."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

A nested read such as `req.body.user.email`, `JSON.parse(text).a.b` or `response.data.x.y` on untyped input, or on a `find()` / `Map#get` result in files without `strictNullChecks`, throws a TypeError when the value is missing. Reads under optional chaining, a guard (including `map.has(key)` before `map.get(key)`, and a guard on the value a `const` alias was read from), an early return, an `assert`/`invariant` call or a `try` are accepted; typed values are left to the compiler. A project parsing its own `package.json` is trusted; when the path is relative to the source file (`import.meta.url`, `__dirname` or `__filename`) and read with Node's `fs`, a field missing from that file on disk, or read after the parsed object was changed or passed elsewhere, is still reported. A write to another field, such as `manifest.main = ...` before reading `manifest.exports['.']`, does not count as a change. For primitive and array fields present in the manifest, the rule accepts built-in members such as `pkg.version.split('.')`, `pkg.name.length` or `pkg.keywords.includes(x)`. For plain objects it checks only their own properties. Inspecting the object with `Object.keys`, `Object.values`, `Object.entries`, `JSON.stringify` or `Array.isArray`, or calling a read-only method such as `join`, `includes`, `slice`, `split` or `replace` on it, does not count as passing it elsewhere. The global checks require the built-in `Object`, `JSON` or `Array`. The rule recognizes read-only receiver methods by name and still tracks the object when supplied as an argument to those methods or to other calls. The fix adds optional chaining and is marked for review: add a default or answer with a 400, or validate the input first.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unguarded-boundary-access": "off" }
}
```
