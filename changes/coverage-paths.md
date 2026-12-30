---
section: Fixed
---

- Coverage reporting now treats Windows and POSIX paths consistently when a sibling package sits under a directory named `tests`. Checking whether a skipped file has already been reported also avoids serializing the path and reason for each lookup.
