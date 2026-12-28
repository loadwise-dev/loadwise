---
id: migration-breaking-rename
title: migration-breaking-rename
description: "A migration renames a column or table that running code may still use."
checker: reliability
group: "Migration safety"
impact: high
fixable: inline
related: [migration-breaking-drop]
---

## What it flags

Renaming a column or table that running application code may still use.

`loadwise rel migrations` suggests a safer change but does not edit your files. Apply it by hand.

## Configuration

To skip this rule for one migration scan, run `npx loadwise rel migrations --ignore migration-breaking-rename`. The migration command does not read `loadwise.config.json`.
