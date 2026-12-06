---
section: Fixed
---

Reliability rules `error-logged-without-stack` and `throw-non-error` now recognize literal non-zero `process.exitCode` failure exits and cloned error objects that spread an error and keep its `stack`, such as `{ ...error, stack: error.stack }`.
