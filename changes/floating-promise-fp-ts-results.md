---
section: Fixed
---

- `floating-promise` again marks an unawaited call as deliberate background work when the helper catches its own failures and returns fp-ts `Either` or `Option` values, even when fp-ts is not installed.
