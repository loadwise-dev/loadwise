---
id: insecure-deserialization
title: insecure-deserialization
description: "Request data is deserialized by a library that can rebuild and run functions from it."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

Request data passed to a deserializer that rebuilds functions from its input: `unserialize` from `node-serialize`, `deserialize` from `serialize-to-js`, or `deepDeserialize` from `funcster`. A crafted payload runs code while it is parsed (CWE-502), for example node-serialize's `_$$ND_FUNC$$_` marker with a trailing `()`.

Parse the input as data with `JSON.parse` and validate it with a schema instead.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "insecure-deserialization": "off" }
}
```
