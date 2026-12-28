---
section: Added
---

- `loadwise check --report-unused-dismissals` reports `loadwise-reviewed` comments and `.loadwise/dismissed.json` entries that no longer match a finding of their rule, as `unused-dismissal` entries in the text output, in an `unusedDismissals` JSON key, and in the exit code. It needs a full scan and judges a comment only when its checker was selected and produced a report, its rule is neither ignored nor turned off, and its file is a non-test source file or template the scan reads.
- `loadwise baseline prune [--dry-run] [--baseline <file>]` removes baseline entries that no longer match a finding and lowers a recorded count to the findings that remain. It needs a full scan, and `--dry-run` leaves the file untouched.
