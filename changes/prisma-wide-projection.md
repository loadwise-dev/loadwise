---
section: Added
---

Performance rule `prisma-wide-projection` flags a Prisma `findUnique`, `findFirst` or `findMany` (and the `OrThrow` variants) without `select` that loads `Json`, `Bytes` or long-text columns the code never reads, so that single-row reads stop fetching large columns for a few scalar fields. It only reports a `const` result read through plain field access, names the unused columns and suggests `select` or `omit`. No fix: a human decides.
