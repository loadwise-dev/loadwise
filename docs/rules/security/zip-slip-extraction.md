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

For node-tar (`tar`), the rule reports `x`, `extract`, `extractSync`, `new Unpack(...)` and `new UnpackSync(...)` when the options literal sets `preservePaths: true` (or its alias `P: true`). node-tar strips `..` and absolute paths from entry names by default; this option turns that off. When the `file` option is a fixed string, the archive is usually one the project ships, so the finding is contextual.

Not covered: `tar-fs`, which has no option to keep unsafe paths, and options passed through a variable or spread, which stay silent because the rule cannot see their value.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "zip-slip-extraction": "off" }
}
```
