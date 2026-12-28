---
section: Changed
---

`loadwise check` marks maintainability as `not-applicable` with reason `no-supported-sources` when a project has no source file it can check, instead of failing with exit code 2. `loadwise maint` on its own still fails.
