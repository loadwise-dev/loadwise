---
id: folder-boundary
title: folder-boundary
description: "An import crosses a folder boundary the team declared."
checker: maintainability
group: "What gets checked"
impact: medium
fixable: manual
related: [file-placement]
---

## What it flags

An import crosses a boundary declared by the team. The policy is off by default. Nothing is reported until you add it under `maintainability` in `loadwise.config.json`:

```json
{
  "maintainability": { "boundaries": [{ "from": "src/domain", "disallow": ["src/http"] }] }
}
```

Filename suffixes outside their allowed folders are reported by [`file-placement`](file-placement.md).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "folder-boundary": "off" }
}
```
