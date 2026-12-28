---
id: large-class
title: large-class
description: "A class has more methods, accessors, constructors or function-valued fields than the configured limit."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

A class has more methods, accessors, constructors or function-valued fields than the configured limit (30 by default). Plain data properties (entities, DTOs) are not counted.

Each method or constructor implementation counts once, even if it has several overload signatures. Abstract members and signatures without a body do not count. A getter and setter with separate bodies count as two implementations.

With the default limit, a class is only shown with `--all-findings` when at least four in five of its members are simple and they take up at least two thirds of its lines. A simple member only reads or stores one value, throws an error, or passes the call on to the method of the same name on one object that they share.

## How to review or fix

Split the class by responsibility.

To change the limit, set it in `loadwise.config.json`:

```json
{
  "maintainability": { "limits": { "largeClassMembers": 40 } }
}
```

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "large-class": "off" }
}
```

This rule checks JavaScript and TypeScript classes only; other languages are not checked. An object with a `level` and `options` sets the rule's thresholds. It takes two options, both positive integers:

- `maxMethods`: the most methods, accessors, constructors and function-valued fields a class can have. Without it, the limit comes from the maintainability policy's `limits.largeClassMembers`, or 30 when the policy does not set it.
- `maxLines`: the most lines of code a class can have, not counting comments and blank lines. Without it, class length is not checked.

A class gets at most one finding. Its length is checked only when its member count is within `maxMethods`.

```json
{
  "rules": {
    "large-class": { "level": "warn", "options": { "maxMethods": 40, "maxLines": 500 } }
  }
}
```

`level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set different options for the files it matches, and its options win over the top-level ones.
