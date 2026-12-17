---
section: Changed
---

`prisma-query-in-loop`, `sequential-http-in-loop` and `array-repeated-find` now trace the collection a loop walks. A small fixed set, such as an array literal, an enum or a list every caller of a non-exported function fills with a literal, makes the finding contextual. A loop over database query rows or request input marks the finding `confidence: "confirmed"` with the traced source; `prisma-query-in-loop` confirms only reads and key-only deletes, and `array-repeated-find` also needs the searched list to be large. Untraced loops keep their current tier. A script started as `main().then(...).catch(...)` with a process exit now counts as a standalone entry point.
