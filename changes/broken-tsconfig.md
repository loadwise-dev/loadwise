---
section: Changed
---

A `tsconfig.json` or `jsconfig.json` that is not valid JSON, or that cannot be read, no longer stops a checker. Loadwise scans what it can, names the broken file in a note and in the report's skipped files, and exits with code 2.
