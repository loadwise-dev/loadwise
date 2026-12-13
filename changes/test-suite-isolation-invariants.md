---
section: Changed
---

- The test suite now runs Git without the developer's global and system configuration and with a fixed test identity, so a global `commit.gpgsign`, hooks path or `core.autocrlf` no longer changes or hangs tests. A skipped test names any `node_modules` folder above the test projects that can change package resolution; set `LOADWISE_STRICT_TEST_ENV=1` to fail instead.
- The network isolation tests now guard every child process, cover `check`, `check --watch`, `lsp`, `fix --patch`, `completion`, `sec`, `rel`, `maint` and `a11y`, and fail when package code outside `perf db` copies the whole environment.
- Test event waits share one generous deadline; set `LOADWISE_TEST_DEADLINE_SCALE` to stretch it on a slow machine.
