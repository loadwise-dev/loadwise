---
section: Fixed
---

`mongodb-uncast-id` distinguishes uncast `$ne` and `$nin` exclusions from equality and inclusion comparisons. It checks nested logical filters, readonly string arrays and single-use local filter and pipeline literals, and follows BSON ObjectId type aliases and local collection aliases.
