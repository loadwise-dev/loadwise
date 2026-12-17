---
id: json-stringify-in-loop
title: json-stringify-in-loop
description: "JSON.stringify runs in a loop. Serialize an unchanged value once and keep changing values inside the loop."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

`JSON.stringify()` runs on repeated loop paths, such as a loop body or a `.map` callback. The rule skips recognized per-item output that depends on the current item or index, such as a mapped return value or a value passed to a console method, pushed to an array or written to a stream. A bare `write()` or `push()` call, such as an injected writer, counts as output unless it is a project function that does not pass its argument on to a stream, array, file or console call. Serialization of a loop-invariant value can still be reported.

A custom replacer can add work for every item, so the rule keeps the warning even for direct stream output. Passing `null` or `undefined`, including through a local `const` alias, uses default serialization. Item-dependent equality comparisons remain exempt.

For global `fetch` bodies and fields in output records, the rule accepts a direct item or a statically named property of that item. A payload that combines the item with growing shared state still reports a finding in those output shapes.

The rule also recognizes a diagnostic call immediately followed by a throw that leaves the loop, when the serialized value is one of its arguments. The value can be passed directly, joined with `+` or a template literal, or placed inside an object or array literal. A diagnostic is a `console.debug`, `console.error`, `console.info`, `console.log` or `console.warn` call, or a logger call recognized by name: a `debug`, `error`, `info`, `log`, `warn`, `fatal` or `trace` method on a receiver named `logger` or `log` (any case) or ending in `Logger`, such as `Logger.warn(...)` or `this.logger.error(...)`. The same logger call without the following throw is still reported.

A `const` set to `JSON.stringify(...)` in its declaration is accepted when its only read passes it to recognized output, such as `const line = JSON.stringify(item); lines.push(line)`.

A variable declared inside the loop can also hold the serialized value through a later `=` assignment, directly or through a conditional branch. On this path, every read of it in the loop must pass it to recognized output or store it in an indexed record, such as `res[key] = { body: stringifiedBody }`. The serialized value must still depend on the current item or index. Any other read, such as passing the variable to a project function, keeps the finding.

Use `--all-findings` to review per-item encodings in output records and migration loops. When the payload changes on each iteration, moving serialization outside the loop would reuse the wrong value. Check whether the same item is encoded more than once.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "json-stringify-in-loop": "off" }
}
```
