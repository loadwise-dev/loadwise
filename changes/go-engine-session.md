---
section: Changed
---

On the Go scan engine, each `loadwise check` process now starts the engine once and sends it all of that process's scan requests, and the security project-file scan runs while the engine scans the TypeScript programs. The maintainability scan also analyzes up to eight files at once instead of four. Reports, notes and exit codes are unchanged. If the engine stops during a scan, the CLI repeats that request in a separate engine process. The JS engine is unchanged.
