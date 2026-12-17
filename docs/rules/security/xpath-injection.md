---
id: xpath-injection
title: xpath-injection
description: "Request data is concatenated into an XPath expression."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Request data in the expression text passed to `select`, `select1`, `evaluate` or `parse` of the `xpath` package, for example `xpath.select("//user[name='" + req.query.name + "']", doc)` over an `@xmldom/xmldom` document. A value such as `' or '1'='1` rewrites the predicate and reads other nodes (CWE-643).

Pass the value as an XPath variable (`xpath.parse('//user[name=$name]').select({ node: doc, variables: { name } })`) or match it against an allowlist first.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "xpath-injection": "off" }
}
```
