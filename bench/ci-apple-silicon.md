# Apple Silicon timing in full CI

Keep the standalone ARM64 VSIX job. In four comparable successful main runs, it finished before the last test job. A replay that appended its work to either Mac shard saved no time and added up to 50 seconds. Separate jobs also let a maintainer retry a test shard without repackaging successful targets.

## Current layout

[`check.yml`](../.github/workflows/check.yml) normally runs macOS tests on code pushes to main and on pull requests with the `full-ci` label. Documentation-only pushes and merge groups skip macOS. If the workflow cannot read a pull request's labels, it takes the `full-ci` path.

- **Tests.** Two `macos-latest` runners use Node 24 and download the shared build. On main, they split the platform-sensitive JavaScript and native suites. On a `full-ci` pull request, one runner takes JavaScript shards 1 and 3 of 4 and the other takes 2 and 4. Each also runs half of the native suite.
- **VSIX.** When the scope selects extension packaging, [`editor-package.yml`](../.github/workflows/editor-package.yml) reuses the same compiler output and tests each target's native packages separately. The macOS targets are `darwin-x64` on `macos-15-intel` and, when the full matrix is enabled, `darwin-arm64` on its own `macos-latest` runner.
- **Scheduling.** The Mac test jobs wait for scope, build and the editor packaging stage. Skipped packaging does not block tests. The `CI passed` gate checks the expected result of each job against the scope.

## December 2, 2026 measurement

These numbers were taken at commit [`05fb49d`](https://github.com/loadwise-dev/loadwise/blob/05fb49d4bbf0ca0a6c337ab09bca0a2a27c22210/.github/workflows/check.yml), before scope selection moved out of the lint job (#1125) and before arm64 VSIX targets were limited to the full matrix (#1128). The current workflow still separates Mac tests and ARM64 packaging, but the dependencies, shared build and test selection have changed since this measurement. [Editor package workflow at that commit](https://github.com/loadwise-dev/loadwise/blob/05fb49d4bbf0ca0a6c337ab09bca0a2a27c22210/.github/workflows/editor-package.yml) · [Investigation #189](https://github.com/loadwise-dev/loadwise/issues/189)

| Successful main run                                                              | Dispatch to `CI passed` | Longest ARM wait | Last job before gate | Replay change on shard 1 / shard 2 |
| -------------------------------------------------------------------------------- | ----------------------: | ---------------: | -------------------- | ---------------------------------: |
| [46868640351](https://github.com/loadwise-dev/loadwise/actions/runs/46868640351) |                  16m45s |               6s | macOS shard 1        |                          +50s / 0s |
| [46878311192](https://github.com/loadwise-dev/loadwise/actions/runs/46878311192) |                  19m31s |           10m08s | macOS shard 2        |                          0s / +39s |
| [46896392108](https://github.com/loadwise-dev/loadwise/actions/runs/46896392108) |                1h05m05s |           14m08s | Ubuntu shard 2       |                            0s / 0s |
| [46771043514](https://github.com/loadwise-dev/loadwise/actions/runs/46771043514) |                1h58m40s |           24m01s | Ubuntu shard 2       |                            0s / 0s |

Full wall time was 42m18s at the median and 1h58m40s in the slowest run. Median ARM64 VSIX timing was 10m11s from dispatch to eligibility, 12m08s from eligibility to runner start, and 59s on the runner. Job eligibility was the later of job creation and lint completion, because lint was then a dependency. Queue time uses the Actions job start timestamp only when the API records a runner or a started step.

The snapshot covered the latest 12 completed main runs, the latest 12 successful main runs, and three issue references. The 12 latest completions were cancelled before any jobs appeared. Of the successful runs, six used the earlier parallel-main policy, two succeeded on retry, and the four above succeeded on their first attempt under serialized main. Only one of these four had all ARM queues below two minutes, and all four predate the latest package-smoke scoping change.

Five Mac test shards were cancelled after roughly 15 minutes without a runner. These failed-job retries kept all six successful VSIX jobs:

| Retry                                                                                                  | Shard 1 queue / execution | Shard 2 queue / execution | Original dispatch to gate |
| ------------------------------------------------------------------------------------------------------ | ------------------------: | ------------------------: | ------------------------: |
| [Release PR 46512513030](https://github.com/loadwise-dev/loadwise/actions/runs/46512513030/attempts/2) |               4s / 19m53s |               7s / 16m20s |                    35m48s |
| [Main 46864455628](https://github.com/loadwise-dev/loadwise/actions/runs/46864455628/attempts/2)       |                3s / 4m54s |               4s / 13m50s |                    30m05s |
| [Main 46747322580](https://github.com/loadwise-dev/loadwise/actions/runs/46747322580/attempts/2)       |            5m04s / 10m00s |  Inherited from attempt 1 |                    37m44s |

**Re-run failed jobs** retries the failed test shard or the failed package job and reevaluates the gate. Run 46896392108 verified both regular and native Mac shards, the ARM64 VSIX smoke and upload, and the presence of all six downloadable artifacts. [Run artifacts](https://github.com/loadwise-dev/loadwise/actions/runs/46896392108#artifacts)

The replay uses attempt-specific Actions job records. It replaces the standalone ARM64 completion with the selected shard's completion plus the observed package time from editor dependency install through upload and job teardown. All other timestamps stay fixed. The replay cannot measure how removing a runner request would change scheduling. Any future comparison should use the same source commit across several low-demand and busy runs, verify both Mac suites and all six VSIX assets, and test independent suite and packaging failures with the existing CI gate and release workflow preserved.
