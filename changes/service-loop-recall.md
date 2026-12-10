---
section: Fixed
---

Performance rule `service-query-in-loop` now recognizes `db.collection('name')` constants backed by a MongoDB driver connection. It counts cursor reads when they run and keeps in-memory collections quiet.
