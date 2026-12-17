---
id: raw-content-disposition-filename
title: raw-content-disposition-filename
description: "Request data is interpolated into a raw Content-Disposition filename parameter."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

Reports request data embedded directly in a `filename` or `filename*` field on a recognized response. The header name must resolve to a constant, and the field must be identifiable in a template or concatenation. Quotes and other characters in filenames can change whether the value follows the disposition grammar. [RFC 6266](https://www.rfc-editor.org/rfc/rfc6266#section-4.1)

Use a Content-Disposition builder or the framework's attachment API so that filename quoting and Unicode handling are applied together. Calls that construct the entire field through these APIs stay quiet. The rule also recognizes built-in URI encoding inside ordinary quoted filename fields. Extended `filename*` fields require the extended parameter encoding rules.

The finding is contextual and has no automatic edit.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{ "rules": { "raw-content-disposition-filename": "off" } }
```
