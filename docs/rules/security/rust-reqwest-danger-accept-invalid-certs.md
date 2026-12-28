---
id: rust-reqwest-danger-accept-invalid-certs
title: rust-reqwest-danger-accept-invalid-certs
description: "Calling danger_accept_invalid_certs(true) on a reqwest client disables TLS certificate verification."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

A reqwest client calls `danger_accept_invalid_certs(true)`. Keep certificate verification enabled or configure an explicit root certificate.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "rust-reqwest-danger-accept-invalid-certs": "off" }
}
```
