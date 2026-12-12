---
section: Added
---

- Ship versioned JSON Schemas for checker, combined, fix and Node reports, and type common finding and coverage details in the Node API.
- Report standalone reliability coverage and distinguish skipped checks from scans with no applicable frontend sources.
- Reduce repeated filesystem and Git lookups in `loadwise check`. Reuse workspace discovery and module resolution within a scan, refresh frontend detection between checks and avoid reparsing incomplete reports.
