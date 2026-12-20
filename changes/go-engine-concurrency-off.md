---
section: Fixed
---

On the Go scan engine, `--concurrency off` (or `LOADWISE_CONCURRENCY=off`) no longer stops `loadwise check`, `loadwise sec` and other scans that include security checks with a usage error and exit code 2. The engine now scans the programs one at a time, with the same report as the JS engine. The Go maintainability scan also uses the file list the CLI already made instead of listing the project a second time, and keeps one more parsed file waiting per worker. In large repositories, the security file listing now resolves folder links on several threads. Reports are unchanged.
