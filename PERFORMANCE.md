# Checker performance

Loadwise has used the Go scan engine since 0.13. The measurements from [version 0.11.0](#version-0110-development-measurements) on were taken before 0.13 and use the JavaScript or native TypeScript engines. The `--engine js`, `--engine native` and `--native` options and the `bench:security` and `bench:traces` scripts named in those sections no longer exist.

## Measuring a local scan

Time `loadwise check` from a local installation to include the Node.js launcher and engine startup. Keep the project revision, checker selection, configuration, output format, worker count and machine fixed. Alternate the order of the versions. Report paired changes and variability for each project. Measure elapsed time, CPU time and peak memory, keeping launcher and engine resource use separate.

- **Cold scan.** Start a new process with `LOADWISE_NO_CACHE=1`. This disables result replay. The operating system can still cache file contents.
- **Unchanged project.** In a fresh shell, set `LOADWISE_REPLAY=1` and point `LOADWISE_CHECK_TIMINGS` to a file outside the checkout. Run the check once to populate the cache, repeat the same command and look for `replayed` in the second run’s timing record. A fresh scan after a cache miss belongs in a separate result.
- **After an edit.** Populate the cache on the original checkout, make one edit and time the next check. Compare its output with a clean scan of the edited code. Restore the starting files between trials.

Check for skipped files, changed findings and differences in coverage before interpreting the timing. A faster result can reflect less work if a checker skipped a file or the default visibility changed.

### Measuring a 0.13 check

Compare the default runs first. Check coverage notes and findings alongside the times. The [0.13 defaults](docs/guides/upgrade-0.13.mdx#why-you-see-fewer-findings) skip some rules that ran in 0.12.3. Time a separate `loadwise check --all-findings` run on 0.13 to see the cost of including those rules. The 0.12.3 CLI lacks this option.

### Candidate measurements, 28 December 2026

On Windows x64 with the refreshed 4-checker `default.pgo` profile (`n78`):

- **Memory-limit verification (`GOMEMLIMIT`, identical output across all 6 runs):** `n8n` at 16 GiB / 8 GiB / 3 GiB completed in 7.86 s / 8.13 s / 24.41 s; `teable` at 16 GiB / 8 GiB / 3 GiB completed in 23.05 s / 23.33 s / 47.59 s.
- **Editor LSP (250-file workspace):** 554 ms startup scan, 497 ms save rescan.
- **Windows x64 VSIX (including bundled engine):** 34.7 MiB (36.4 MB).

### Development measurements, 23 December 2026

On a Windows x64 desktop with 64 GiB of RAM, each command started a fresh process on the [pinned checkouts](bench/corpus/manifest.json) with result caching disabled. The table shows medians of three JSON checks including launcher startup. Default runs alternated between the published 0.12.3 CLI and the 0.13 candidate. The last column was measured separately. The two versions check different rules, so these timings include changes in coverage.

| Project | 0.12.3 default | 0.13 default | 0.13 with `--all-findings` |
| ------- | -------------: | -----------: | -------------------------: |
| Rallly  |        11.30 s |       0.49 s |                     1.02 s |
| Umami   |         9.43 s |       0.55 s |                     1.11 s |

The larger projects below used the **engine directly**, excluding the launcher. Times and peak working sets are medians of three default JSON checks, except for the single Teable run with all findings. Peak working set measures resident memory for that process.

| Project                   |    Time | Peak working set |
| ------------------------- | ------: | ---------------: |
| n8n                       |  5.34 s |         9.94 GiB |
| Lobe Chat                 |  4.85 s |         9.66 GiB |
| Twenty                    |  4.37 s |         8.52 GiB |
| Medusa                    |  2.50 s |         4.47 GiB |
| Teable (`--all-findings`) | 25.23 s |        10.88 GiB |

n8n required eight batches, which limits cross-file analysis. Teable reached the call-chain depth limit. See the [candidate review](bench/corpus/reviews/0.13-candidate.md) for measured coverage and limitations.

## Limiting memory and workers

`GOMEMLIMIT`, for example `8GiB`, gives the engine a soft memory limit. Leave room for the launcher and other work on the same machine. `--concurrency <n|auto|off>` limits how many TypeScript programs are built in parallel. `LOADWISE_MAINT_WORKERS` sets an upper bound for maintainability workers.

## Historical measurements (pre-0.13)

Measurements from versions 0.1.0 through 0.11.0 (before the Go scan engine) are archived in [bench/history/performance-pre-0.13.md](bench/history/performance-pre-0.13.md).
