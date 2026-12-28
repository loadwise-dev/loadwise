---
id: data-access-boundary
title: data-access-boundary
description: "A file outside the approved paths imports a configured database driver or ORM."
checker: maintainability
group: "What gets checked"
impact: medium
fixable: manual
---

## What it flags

A JS/TS file outside the approved paths imports a configured database driver or ORM module at runtime. Static imports, re-exports, `import x = require()`, literal dynamic imports and unshadowed `require()` calls are checked. The policy is off by default. Nothing is reported until you add it under `maintainability` in `loadwise.config.json`:

```json
{
  "maintainability": { "dataAccess": { "modules": ["pg"], "allowIn": ["src/data"] } }
}
```

By default, the policy follows TypeScript compiler emit and honors `verbatimModuleSyntax`. For a project that runs TypeScript source directly in Node.js, set `dataAccess.typescriptExecution` to `"node"`. This preserves empty named imports and re-exports as runtime dependencies while still allowing explicit `import type` and `export type` declarations.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "data-access-boundary": "off" }
}
```
