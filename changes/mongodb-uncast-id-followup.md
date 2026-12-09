---
section: Fixed
---

`mongodb-uncast-id` distinguishes uncast `$ne` and `$nin` exclusions from equality and inclusion comparisons. For collections with an ObjectId-typed `_id` or same-file ObjectId evidence, it also checks nested logical filters, readonly string arrays, and single-use filter, pipeline and logical-branch literals. It follows BSON ObjectId type aliases and local collection aliases.
