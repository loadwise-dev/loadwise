---
section: Fixed
---

`loadwise check` is much faster on large projects. Three checks re-read the whole file for every call (`vm-sandbox-escape` for safe-eval libraries, the Node `vm` checks and `upload-without-size-limit`), `reduce-copy-accumulator` searched other configs for callers even after the current program's callers had settled the answer, and every program of a monorepo or of a batched config read and parsed all sibling configs again. The shared perf, rel, sec and a11y pass on n8n (27,000 files) drops from about 550 s to about 300 s with identical findings.
