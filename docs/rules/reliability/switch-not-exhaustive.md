---
id: switch-not-exhaustive
title: switch-not-exhaustive
description: "A switch over a union or enum has no default and misses members, so the missing value leaves the result undefined."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A `switch` over a union of string or number literals, or an enum, names only some members and has no `default`, and the function then returns nothing for the rest or a variable declared without a value is read afterwards. The message names each missing member, including `null` and `undefined` under strict null checks. It uses the member name for an enum, such as `Color.Blue`.

For an unexported top-level `function` declaration in a module, direct calls can narrow the members that reach the switch. The switch must test a parameter or a statically named property supplied by an object-literal argument. Arrow functions, methods, nested or exported functions, and functions with indirect callers use the type at the switch. A `for...of` loop over a `const` array of literals typed `readonly` supplies those literals when the array is unexported and used nowhere else in the same file, or imported from another module.

A function whose declared return type admits `undefined` or `void`, such as `string | undefined`, may fall off the end on purpose, and an unset variable rendered only as a JSX child (`<p>{note}</p>`) renders nothing; neither is reported.

This rule is hidden by default except when Loadwise confirms the following behavior. A directly called function can return a value this switch omits. The next statement passes an uninitialized result to another function. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add the missing cases, or a `default` that throws.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "switch-not-exhaustive": "off" }
}
```
