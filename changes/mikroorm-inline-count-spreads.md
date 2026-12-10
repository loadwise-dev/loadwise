---
section: Fixed
---

The performance rule `orm-count-for-existence` recognizes inline tuple spreads in MikroORM EntityManager counts when the arguments supply only an entity and optional filter. The suggested existence read keeps the original entity and filter.
