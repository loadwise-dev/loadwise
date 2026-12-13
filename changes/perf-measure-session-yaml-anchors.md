---
section: Fixed
---

- `perf db --measure` keeps the read-only session after a measurement statement fails inside its rolled-back transaction, such as a lock timeout on `CREATE INDEX`, so the remaining queries are still explained and the findings are kept.
- `rel contracts` refuses a YAML OpenAPI document whose anchors times aliases exceed a fixed limit, instead of spending minutes resolving them.
