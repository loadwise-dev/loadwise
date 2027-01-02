# Go Engine 31-Repository Baseline Transition

This document records the reviewed transition of `bench/corpus/scores.json` and `bench/corpus/scorecard.md` from the legacy 17-repository `1fed925dd` JS baseline (`loadwise@0.12.2`) to the 31-repository Go engine baseline (`feat/engine-summaries-graph-bounds-and-speed`, PR #1712).

## Why `1fed925dd` Cannot Be Re-Established on the 31-Repository Corpus

Per `bench/corpus/README.md` ("Changing the corpus"), commit `1fed925dd6250d5b24be00a6ce4e66f6eda4a2c7` was checked out in an isolated worktree, built cleanly, and run against all 31 pinned repositories (`--concurrency 3 --heavy-concurrency 1`). Strict promotion was blocked because `1fed925dd`:

- Completed only **146 / 155 units** (timed out on all 5 `nocodb` units; skipped files in `ToolJet.a11y`, `dittofeed.perf`, `dittofeed.sec`, and `dittofeed.a11y`).
- Produced **8 partial units** (6 newly skipped beyond `juice-shop.maint` and `juice-shop.rel`: `PeerTube.maint`, `ToolJet.maint`, `dittofeed.maint`, `dittofeed.rel`, `medusa.maint`, `typebot.io.maint`).
- Had **47 rules below the 80% precision floor** (`perf` 61.78%, `rel` 55.22%, `maint` 87.00%, `sec` 61.44%, `a11y` 87.50%).
- Required **4,100,751 ms (~68.3 min)** cumulative unit time vs **195,882 ms (~3.3 min)** for the Go engine (~20.9× slower).

## Direct 146-Shared-Unit Comparison (`1fed925dd` JS → Go Engine)

On identical units (`146` shared repo/checker pairs), pinned commits, and label files:

| Checker   | Old TP / FP / Miss   | New TP / FP / Miss   | TP stayed visible | TP hidden by policy | TP now contextual | TP genuinely undetected | New TP from old miss | FP eliminated | New FP |
| --------- | -------------------- | -------------------- | ----------------: | ------------------: | ----------------: | ----------------------: | -------------------: | ------------: | -----: |
| `perf`    | 388 / 240 / 10       | 210 / 2 / 188        |               204 |                 169 |                15 |                   **0** |                   +6 |       **239** |      1 |
| `rel`     | 254 / 206 / 16       | 158 / 0 / 112        |               146 |                 105 |                 3 |                   **0** |                  +12 |       **206** |      0 |
| `maint`   | 415 / 62 / 0         | 408 / 23 / 7         |               408 |                   4 |                 3 |                   **0** |                    0 |        **39** |      0 |
| `sec`     | 247 / 155 / 8        | 60 / 2 / 195         |                60 |                 186 |                 0 |                   **1** |                    0 |       **153** |      0 |
| `a11y`    | 210 / 30 / 5         | 214 / 4 / 1          |               209 |                   0 |                 1 |                   **0** |                   +5 |        **26** |      0 |
| **Total** | **1,514 / 693 / 39** | **1,050 / 31 / 503** |         **1,027** |             **464** |            **22** |                   **1** |              **+23** |       **663** |  **1** |

Of the 487 old `1fed925dd` TPs no longer in default output:

- **464 (95.3%)** remain detected behind default visibility policy (`--all-findings`).
- **22 (4.5%)** remain detected as `contextual` (`--all-findings`).
- **1 (0.2%)** is genuinely undetected: `sec/secret-compared-non-constant-time` in `cal.com` `apps/web/lib/validateCsrfToken.ts:8` (where `next/headers` is uninstalled so `cookieToken` has unresolved type). Zero genuinely undetected TPs in `perf`, `rel`, `maint`, and `a11y`.
- **663 FPs were eliminated** (net **-662 FPs**) and **+23 new TPs** were recovered from old misses.

## Promoted 31-Repository Go Baseline Metrics

Full scan (`155 / 155` units, `0` skipped, `2` pre-existing partial units `juice-shop.maint` and `juice-shop.rel`, `0` rules below the 80% floor, `195,882 ms` total):

| Checker |  TP |  FP | Missed |   Precision | Recall |
| ------- | --: | --: | -----: | ----------: | -----: |
| `perf`  | 212 |   2 |    190 |  **99.07%** | 52.74% |
| `rel`   | 166 |   0 |    114 | **100.00%** | 59.29% |
| `maint` | 430 |  25 |      8 |  **94.51%** | 98.17% |
| `sec`   |  69 |   4 |    200 |  **94.52%** | 25.65% |
| `a11y`  | 240 |   6 |      1 |  **97.56%** | 99.59% |
