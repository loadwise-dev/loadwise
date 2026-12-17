---
id: web-server-version-exposed
title: web-server-version-exposed
description: "An Nginx or Apache config explicitly adds the server version to response headers."
checker: security
group: "Rules"
impact: low
fixable: manual
---

## What it flags

An explicit Nginx `server_tokens on;` or an Apache `ServerTokens` value of `Full`, `OS`, `Minor`, `Min` or `Minimal`, which add the exact server version to the `Server` header and error pages. Leaving the directive out is not reported. Impact is low: hiding the version slows down matching the server to known vulnerabilities but does not fix them.

```nginx
server_tokens off;
```

No automatic fix: a human decides.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "web-server-version-exposed": "off" }
}
```
