---
id: serial-awaits-in-literal
title: serial-awaits-in-literal
description: "An array or object literal awaits two or more independent values one after another."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

An array or object awaits multiple values in order. The `Promise.all` edit requires review for shared resources, concurrency limits and failure ordering.

This rule is hidden by default except when Loadwise confirms the following behavior. Every value this literal awaits is a database read outside a transaction, so the reads do not depend on each other. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "serial-awaits-in-literal": "off" }
}
```
