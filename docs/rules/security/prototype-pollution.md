---
id: prototype-pollution
title: prototype-pollution
description: "Request data can supply keys to a write or merge that can modify an object prototype."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A request-controlled key is written through a nested path, or the whole request goes to lodash `merge`, `defaultsDeep`, a path `set` or an unguarded local deep merge.

A key guard keeps a write quiet when it excludes `__proto__` and `constructor` on the path to the write, plus `prototype` when the indexed object can be called, because only a function's `prototype` reaches a shared object. The guard can test an array literal (`['__proto__', 'constructor'].includes(key)`) or call `BLOCKED.has(key)`, where `BLOCKED` is a `const` declared as `new Set([...])` with string literals that list the required keys. The set must not be exported, and every other reference to it in the file must be a `.has()` call or a `.size` read. A set declared with `let` or missing one of the keys, an alias, a computed call such as `BLOCKED['delete'](...)`, or passing the set to a function keeps the write reported.

A call into lodash, lodash-es, dot-prop or object-path is contextual when the installed release already skips `__proto__` and `constructor` keys (lodash and lodash-es 4.17.21, dot-prop 5.1.1, object-path 0.11.8 or later).

In a recursive merge, `target[key] = target[key] ?? {}` (also with `||` or an empty array) stores back the value it read and is not reported. The recursive merge call and the leaf write are still reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prototype-pollution": "off" }
}
```
