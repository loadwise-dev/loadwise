---
section: Fixed
---

Performance rules `orm-query-in-loop` and `service-query-in-loop` now resolve source-only MikroORM entity managers and Payload `BaseDatabaseAdapter` operations inside loops, including managers named through a namespace import or a local type alias.
