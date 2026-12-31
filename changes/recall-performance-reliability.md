---
section: Changed
---

- Performance and reliability rules now confirm more real problems by default, such as repeated linear lookups in rows read from a database, missing `lean()` and `raw` reads, floating promises and read-modify-write updates.
- `secret-compared-non-constant-time` now recognizes values from the awaited Next.js `cookies()` and `headers()`.
