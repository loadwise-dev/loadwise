---
id: file-placement
title: file-placement
description: "A file with a configured suffix sits outside its allowed folders."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
related: [folder-boundary]
---

## What it flags

A filename suffix occurs outside its allowed folders. The policy is off by default. Nothing is reported until you add it under `maintainability` in `loadwise.config.json`:

```json
{
  "maintainability": { "placement": [{ "suffix": ".controller.ts", "under": ["src/controllers"] }] }
}
```

Imports that cross a declared boundary are reported by [`folder-boundary`](folder-boundary.md).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "file-placement": "off" }
}
```
