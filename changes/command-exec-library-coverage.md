---
section: Changed
---

Security rule `command-injection` now also checks cross-spawn (`spawn`, `spawn.sync`, `spawnSync` with `shell` or `sh -c`) and the execa and zx `$` templates. The templates quote each value, so they are reported only when a value becomes the script of `sh -c`, `bash -c` or `cmd /c`, or when execa's `shell` option joins the arguments into one command line. Reliability rule `child-process-without-error-listener` now also checks cross-spawn `spawn`, which returns a `ChildProcess`.
