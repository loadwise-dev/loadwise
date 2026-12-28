---
id: java-jdbc-query-in-loop
title: java-jdbc-query-in-loop
description: "A JDBC query executes inside a Java loop instead of batching."
checker: performance
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

A JDBC query executes inside a Java loop instead of batching.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise perf polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example

```java
for (String id : ids) {
    statement.setString(1, id);
    statement.executeQuery();
}
```

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "java-jdbc-query-in-loop": "off" }
}
```
