---
section: Fixed
---

Maintainability scans list skipped non-JavaScript files in the same order on every run. The notes and `skippedFiles` followed the order in which the parser's threads finished, so two runs over the same code could differ.
