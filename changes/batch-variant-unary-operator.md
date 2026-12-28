---
section: Fixed
---

The `service-query-in-loop` fix no longer calls an existing batch method that writes a value with a different unary operator, such as `-score` instead of `+score`.
