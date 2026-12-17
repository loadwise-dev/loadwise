---
id: discarded-signature-verification-result
title: discarded-signature-verification-result
description: "A standalone call discards the result of Node.js synchronous signature verification."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A standalone four-argument call to Node.js `crypto.verify()` discards the boolean verification result. Check that result before accepting the signed data, or return it to the caller. Calls using the callback overload deliver the decision to the callback.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "discarded-signature-verification-result": "off" }
}
```
