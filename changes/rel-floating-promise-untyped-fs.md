---
section: Fixed
---

Reliability rule `floating-promise` now recognizes promise-returning `fs-extra` and `fs/promises` methods even when `@types/fs-extra` or `@types/node` is absent and the return type degrades to `any`, including `fs-extra/esm`, `fs.promises`, inline `require(...)` receivers, and `.then()` or `.finally()` chains without a rejection callback.
