---
id: compose-hardcoded-secret
title: compose-hardcoded-secret
description: "A Docker Compose service supplies a secret as a literal environment value."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A docker-compose `environment:` entry sets a secret-looking key to a literal value instead of a substitution or secret.

By default only one proven form shows: a signing or encryption key, such as `JWT_SECRET`, `AUTH_SECRET` or `ENCRYPTION_KEY`, written out for a service with `restart: always` or `unless-stopped` that does not set `NODE_ENV` to development. A path that names local work, tests, benchmarks, demos or examples is left out. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. A signing or encryption key is written into this Compose file, so every deployment that uses the file unchanged shares it. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "compose-hardcoded-secret": "off" }
}
```
