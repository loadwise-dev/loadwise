---
section: Changed
---

- Loadwise scans with a new engine written in Go, built on TypeScript's Go compiler. It is the only scan engine. It comes in an optional package for your platform, `@loadwise/engine-<platform>-<arch>`, for Windows 10 or later, macOS 13 or later and Linux, on x64 and ARM64, so do not install with `--omit=optional`. When a source scan includes an `engine` field in JSON, its value is `go`. See [Upgrade to 0.13](https://loadwise.mintlify.app/guides/upgrade-0.13).
- Performance, reliability, security and accessibility checks scan independent TypeScript programs (several tsconfig projects, or the batches of one large config) in parallel. `--concurrency <n|auto|off>` (or `LOADWISE_CONCURRENCY`) sets how many.
- A scan respects the memory and processor limits of a Linux container or systemd unit. `GOMEMLIMIT` sets a soft memory limit yourself. `NODE_OPTIONS=--max-old-space-size` no longer limits one.
- `LOADWISE_CHECKER_TIMEOUT_MS` limits the whole check instead of each checker. When it passes, no report is printed and the run exits 2.
- JavaScript and TypeScript files over 10 MiB or nested more than 3,000 levels are listed as skipped (exit code 2). The size limit excludes declaration files. At most 500 automatic fixes are offered per file in one run.
- `editor setup` rejects a `.vscode/tasks.json` with unquoted keys or single-quoted strings, and `editor doctor` no longer reports "Native TypeScript".
