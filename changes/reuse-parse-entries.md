---
section: Changed
---

Scans reuse parsed scripts when JSX detection cannot change their module status. Repeated lookups also avoid allocating unused parse entries.
