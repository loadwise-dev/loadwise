---
section: Fixed
---

An input path longer than the ast-grep command line limit now ends `loadwise maint` with a usage error instead of an unexpected-error report. If the ast-grep binary cannot start (on Windows, a path over `MAX_PATH` surfaces as `ENOENT`), the files in that batch are reported as unparsed and the scan ends with incomplete coverage rather than crashing.
