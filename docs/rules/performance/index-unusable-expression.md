---
id: index-unusable-expression
title: index-unusable-expression
description: "A function or expression on an indexed column keeps the index from being used."
checker: performance
group: "Schema-aware index checks"
impact: high
fixable: inline
---

## What it flags

A function or expression on an indexed column prevents the index from being used.

This rule is hidden by default except when Loadwise confirms the following behavior. The schema indexes this column, and the way the query transforms or matches the value prevents that index from serving the filter. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "index-unusable-expression": "off" }
}
```
