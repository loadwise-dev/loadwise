---
id: ldap-filter-injection
title: ldap-filter-injection
description: "Request data reaches an LDAP search filter without RFC 4515 filter escaping or a filter builder."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Request data interpolated into the filter of an `ldapts` or `ldapjs` search call, with no RFC 4515 escaping of the value and no filter builder in between.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ldap-filter-injection": "off" }
}
```
