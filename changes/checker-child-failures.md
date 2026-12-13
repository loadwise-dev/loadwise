---
section: Fixed
---

- A checker that the system kills or that crashes reports the signal or exit code with advice (run fewer checkers with `--only`, or raise `NODE_OPTIONS=--max-old-space-size`), and an oversized checker output names the checker, the limit and how to narrow the scan.
- Checker child processes are stopped, including their process tree on Windows, when `loadwise check` is interrupted or exits. The opt-in `LOADWISE_CHECKER_TIMEOUT_MS` stops only the checker that runs too long; the reports of the other checkers are kept, including when `scan()` runs the check.
