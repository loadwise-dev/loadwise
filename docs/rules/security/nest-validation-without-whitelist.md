---
id: nest-validation-without-whitelist
title: nest-validation-without-whitelist
description: "A NestJS ValidationPipe permits properties outside the validated DTO."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

A NestJS `ValidationPipe` is created without `whitelist: true`, so undeclared properties reach handlers. Without `forbidNonWhitelisted` it is contextual.

This rule is hidden by default except when Loadwise confirms the following behavior. A request body with a class-validator DTO goes through this pipe, and properties the DTO does not declare reach the handler. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "nest-validation-without-whitelist": "off" }
}
```
