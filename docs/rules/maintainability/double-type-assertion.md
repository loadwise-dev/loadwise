---
id: double-type-assertion
title: double-type-assertion
description: "A value is cast through unknown or any to a second type, bypassing the type checker."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

`value as unknown as T` and `value as any as T`, which turn off the type checker for that value. Test files, declaration files, fixtures, docs, examples, generated and vendored code are skipped. A cast whose target type refers to a type parameter of an enclosing function, method, class or interface, such as `as unknown as Partial<Row>` inside a generic over `Row`, is also skipped, because TypeScript cannot relate a value to an unresolved type parameter. A cast to a bare type parameter with an `extends` constraint, such as `item as unknown as T` inside a generic over `T extends MenuItem`, still reports: a plain `item as T` is checked against the constraint, and the double cast skips that check. It stays quiet when the value's own type is generic in the same file, such as another type parameter, because TypeScript rejects a direct cast between two type parameters.

Some findings are only shown with `--all-findings`:

- the cast is in a package inside the top-level `test/`, `tests/` or `e2e/` folder, or in test support code, as described for [explicit-any](explicit-any.md);
- a comment above the cast, or at the end of its line, says why the types of an imported package do not fit, and names that package or something imported from it. A package linked with `workspace:`, `link:` or `file:` does not count, because its types can be corrected. For example, `// Cast needed because the Grid types are missing this option.` counts. `// Cast to the grid type.` does not, because it gives no reason.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "double-type-assertion": "off" }
}
```
