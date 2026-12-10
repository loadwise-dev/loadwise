---
section: Fixed
---

Performance rule `service-query-in-loop` now recognizes `db.collection('name')` constants in packages that declare the `mongodb` driver, so a call to an untyped Mongo DAO helper for each item of a typed array or collection is reported.
