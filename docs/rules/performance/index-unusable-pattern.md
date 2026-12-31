---
id: index-unusable-pattern
title: index-unusable-pattern
description: "A predicate such as a leading-wildcard LIKE cannot use an ordinary index."
checker: performance
group: "Schema-aware index checks"
impact: high
fixable: inline
---

## What it flags

A predicate such as a leading-wildcard `LIKE` cannot use an ordinary index.

This rule is hidden by default except when Loadwise confirms the following behavior. The schema indexes this column, and a match with a leading wildcard cannot use that index. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-unusable-pattern": "off" }
}
```
