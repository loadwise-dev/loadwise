---
section: Fixed
---

- Report repeated Payload reads when an access denial is the only early exit and every successful path queries the database.
- Explain eager promise allocation when a semaphore limits the main task but the error handler may schedule additional work.
