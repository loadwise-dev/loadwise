---
section: Fixed
---

- A maintainability `--fix` on a file with mixed line endings now changes only the fixed lines and keeps every other line ending, so the edit is no longer a whole-file diff and is no longer refused under `--staged` or `--changed-since`.
- When `--fix` applies a fix to a unique matching statement away from the reported line because the file changed since the scan, it now prints the line it actually edited next to the line the report showed, even when earlier fixes of the same run had already moved the statement.
