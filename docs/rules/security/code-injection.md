---
id: code-injection
title: code-injection
description: "Request-controlled input becomes source code evaluated by the application."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

Request data is evaluated as code: `eval`, `new Function`, `vm`, a string timer callback, or `require`/`import()` of a request path. node-serialize and similar function-reviving deserializers are reported as [`insecure-deserialization`](insecure-deserialization.md).

By default only one proven form shows: request data that reaches `eval`, `Function` or a `vm` function through at most one function. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. Request data reaches a call that runs it as code. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "code-injection": "off" }
}
```
