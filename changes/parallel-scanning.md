---
section: Changed
---

- The performance, reliability, security and accessibility checkers scan independent TypeScript programs (several tsconfig projects, or the batches of one oversized config) on worker threads, largest first. Findings, skipped files and coverage notes are merged in the serial order, so the JSON report is the same as a serial scan's. `--concurrency <n|auto|off>` (or `LOADWISE_CONCURRENCY`) sets the worker count: `auto`, the default, uses up to half the CPU cores and no more workers than free memory holds for the largest program, and stays serial for a single program or small projects. `loadwise check` gives each checker it runs side by side an equal share of the cores and memory, and free memory honours a container's memory limit where Node can read it; `off` scans one program at a time as before. A worker that stops (for example, out of memory) hands its program back to the main thread. The native engine (`--engine native`) still scans serially.
- The batches of one oversized config share their parsed lib and `node_modules` declaration files, as separate configs already did.
