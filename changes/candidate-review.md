---
section: Fixed
---

- The CLI explains how to resolve an engine startup failure when the operating system denies execution.
- Standalone scans accept leading global flags. A path named `--report-crashes` after `--` stays a path. An unavailable temporary folder or an incomplete editor hint no longer overrides the scan result.
- Vue wrappers that repeat a child control's action or toggle its checked value can now be reviewed with `--all-findings`. Other nested controls still need a keyboard path.
- `ts-suppression-without-reason` recognizes specific notes above a single-line suppression that explain a missing property or an unsupported API.
- `index-redundant-prefix` asks you to verify whether two matching constraints share an index before changing a SQL migration.
