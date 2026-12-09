---
section: Fixed
---

`mysql-last-insert-id-on-pool` recognizes ID lookups on a mysql2 pool inside an inline INSERT callback, including calls through immediately invoked functions, same-pool query callbacks, and callable overloads. It keeps const aliases of direct and destructured connection parameters quiet.
