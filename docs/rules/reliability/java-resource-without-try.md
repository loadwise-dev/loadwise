---
id: java-resource-without-try
title: java-resource-without-try
description: "A Java stream, reader or connection is opened outside try-with-resources, so an exception leaks it."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A stream, reader, writer or JDBC connection is opened outside try-with-resources and not closed by a later `try`/`finally`, returned or stored, so an exception leaks it. A direct assignment in the block or its finally clause counts as storage. An assignment inside a branch or deferred callback does not.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "java-resource-without-try": "off" }
}
```
