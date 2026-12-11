---
section: Fixed
---

The reviewed `async-callback-unhandled-rejection` fix no longer inserts a bare `logger.error` call based on a class field, object property or unrelated local variable.
