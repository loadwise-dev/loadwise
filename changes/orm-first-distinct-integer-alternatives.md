---
section: Fixed
---

Report unbounded Knex and Objection first-row reads when simple OR branches pin the same key to different integer values, including `bigint` literals. A `whereNull()` or `whereNotNull()` test on another column no longer hides those reads.
