---
id: angular-bypass-security-trust
title: angular-bypass-security-trust
description: "DomSanitizer.bypassSecurityTrust* is called on a dynamic value, which turns off Angular's built-in sanitization."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

DomSanitizer.bypassSecurityTrust* is called on a dynamic value, which turns off Angular's built-in sanitization.

A bracket call with a literal method name, such as `this.sanitizer['bypassSecurityTrustHtml'](value)`, is read like a dot call. A computed method name is not reported.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "angular-bypass-security-trust": "off" }
}
```
