---
id: zip-slip-extraction
title: zip-slip-extraction
description: "An archive entry controls an extraction path without a recognized containment check."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An archive entry name (adm-zip, yauzl, unzipper, tar-stream, jszip, node-stream-zip) reaches a file write without a prior containment check. The trace follows aliases, destructuring and local call hops.

For node-tar (`tar`), the rule reports `x`, `extract`, `extractSync`, `new Unpack(...)` and `new UnpackSync(...)` when the options literal sets `preservePaths: true`. The command functions also accept the alias `P: true`; the `Unpack` classes read only `preservePaths`. When both keys are set, tar 7 keeps the one defined later and tar 8.1 uses `preservePaths`, so the rule reports only when both versions keep paths. A spread or a computed key that is not a literal after the option makes its value unknown, so the rule stays silent. node-tar strips `..` and absolute paths from entry names by default; this option turns that off. When the `file` option is a fixed string, the archive is usually one the project ships, so the finding is contextual.

Not covered: `tar-fs`, which has no option to keep unsafe paths, options passed through a variable, which stay silent because the rule cannot see their value, and aliased or bracket-form calls (`const t = tar`, `tar['x']`), which the shared import resolver does not follow.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "zip-slip-extraction": "off" }
}
```
