---
id: js-yaml-unsafe-schema
title: js-yaml-unsafe-schema
description: "A resolved js-yaml loader enables JavaScript-specific YAML constructors."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Reviews js-yaml calls when the source compiler's existing module resolution identifies the installed package version. The rule recognizes v3 default full loading, explicit v3 full schemas, and a v4 default schema extended with the js-yaml-js-types aggregate. v4 data-only defaults stay quiet. When js-yaml is not installed, or its version cannot be established, calls are judged as v4: only the explicit `DEFAULT_SCHEMA.extend(...)` schema with the js-yaml-js-types aggregate reports, since that API exists only in v4. Calls also stay quiet when the loader binding or effective options cannot be established. This includes options with a custom prototype and no own schema. [js-yaml migration notes](https://github.com/nodeca/js-yaml/blob/master/CHANGELOG.md#400---2021-01-03)

Review where the source data comes from and use a schema limited to the necessary data types at untrusted boundaries. The finding is contextual and report-only.

Use the default JavaScript engine or `--engine js` for this rule. The native engine does not expose the package version metadata it needs.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{ "rules": { "js-yaml-unsafe-schema": "off" } }
```
