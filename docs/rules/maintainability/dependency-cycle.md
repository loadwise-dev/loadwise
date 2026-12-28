---
id: dependency-cycle
title: dependency-cycle
description: "An eager chain of internal imports leads back to the module it started from."
checker: maintainability
group: "What gets checked"
impact: high
fixable: inline
---

## What it flags

An eager internal dependency path returns to its starting module. One ordered example path is shown per strongly connected component. An import read in a top-level `try` or `finally` block, or in the body of a plain function called immediately, runs at load time and counts as eager. Reads in a `catch` block, an async or generator function, or a function called later are deferred. Deferred loads can still be checked against folder boundaries.

For example, these two files use each other while they load:

```typescript
// a.ts
import { b } from './b';
export const a = b + 1;

// b.ts
import { a } from './a';
export const b = a + 1;
```

## Inline fix

Turns an import whose names are used only as types into `import type`, which removes that edge from the runtime cycle.

## Example from the editor

```typescript
// shared/price.ts
export const lineTotal = (price: number, units: number) => price * units;
```

If a shared calculation caused the cycle, move it to a module that imports neither caller. Each original module can then import lineTotal directly from the shared module.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dependency-cycle": "off" }
}
```
