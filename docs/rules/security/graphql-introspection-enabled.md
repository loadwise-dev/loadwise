---
id: graphql-introspection-enabled
title: graphql-introspection-enabled
description: "A GraphQL server explicitly enables schema introspection."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

A GraphQL server config turns on `introspection`, `playground` or `graphiql` with a literal `true`. Expressions are not judged.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "graphql-introspection-enabled": "off" }
}
```
