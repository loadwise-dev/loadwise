---
section: Fixed
---

`service-query-in-loop` reports the same related query location for a call on a union of service classes whatever order the files were checked in. Loadwise now picks the first implementation by file name and position, instead of the one the TypeScript checker happened to resolve first.
