# Checker performance

The Windows x64 measurements below include multi-file fix timings for 0.8.0 and [scan benchmarks from 0.11.0 development](#version-0110-development-measurements). Use the commands below to measure on your own code and hardware.

## Profiling checker processes and reliability checks

Run `npm run build` and then `npm run bench:profile -- --files 12`. The benchmark generates 12 TypeScript services and one JSX component in a temporary directory. It runs all five checkers, appends a comment to one service and scans again in a fresh CLI process. The first run starts with an empty scan cache. The OS file cache can be warm. Both runs must cover every generated source, skip no files and produce the same sorted diagnostic signature, including duplicate counts, rule IDs, paths, lines and columns. The benchmark removes its fixture and raw profiles on exit.

Use `npm --silent run bench:profile -- --files 12` for JSON suitable for redirection. Record the commit, Node and compiler versions, worker settings and machine limits. Repeat at each input size on the same runner. Check that signatures match across revisions before comparing medians or investigating a traversal.

- Each Node process reports its lifetime peak resident memory in MiB, including worker threads. `sampledTreeMiB` sums the last RSS reading for each process in the same 25 ms window and reports the largest observed sum. Synchronous analysis can delay samples, shared pages can be counted more than once and non-Node tools are outside this measurement. Use a runner or container memory monitor for hard limits.
- V8 samples CPU stacks every 250 microseconds and heap allocations at a 16 KiB interval. The report attributes samples to the outermost `check*` function under `lib/reliability`, including its callees. One function can implement several rules. `cpuUs` estimates sampled time. `retainedBytes` estimates sampled allocations still present at profile capture. Short calls can receive no samples. Profiling adds overhead, so use the ordinary timing benchmarks for throughput.
- `LOADWISE_MAINT_WORKERS` sets a positive upper bound for maintainability workers. The default parallel path starts at 600 JavaScript or TypeScript sources and uses up to eight workers, subject to available CPUs. The small fixture exercises the sequential path. `NODE_OPTIONS=--max-old-space-size=4096` limits V8 old space per process. Total resident memory can exceed that setting.

## Checking cache reuse and compiler agreement

After `npm run build`, run `npm run bench:incremental` to compare six edits in a temporary Git project. The edits add a finding, introduce a dependency cycle, delete and rename files, change TypeScript coverage and disable a rule. Each edit must invalidate both the shared source scan and the maintainability scan. An unchanged repeat must hit both caches. Both runs must match the clean scan's JSON output and exit status.

The benchmark also compares `check --uncommitted` with the clean scan's findings on changed lines. It lists findings excluded because a rule was skipped or only partly covered. Read that column alongside the timings. Pass `-- --keep` to inspect the fixture afterward.

With the optional native compiler installed, run `npm run bench:parity:fixtures` for the small CI comparison or `npm run bench:parity -- --require-scanned-files <projectDir>` for your project. The harness compares performance, reliability and security on each project and adds accessibility when it detects frontend sources. It checks file counts, skipped paths, exit status, duplicate findings, locations, contextual status, fix eligibility, selection keys and ordered edits. The flag requires each selected checker to scan at least one file with each engine.

## Multi-file fix verification

Build the checkout with `npm run build`, then run `node bench/fix-verification.mjs`. To compare revisions, build a second checkout with the same dependency versions and pass `--baseline <second-checkout>/dist/lib/shared/fix.js`. Each scenario runs in a fresh process against 32 background modules. The clean and formatted batches edit eight files. The third scenario introduces a diagnostic in an earlier staged file and requires the verifier to isolate the responsible fix.

The table compares two Loadwise 0.8.0 revisions from December 2, 2026. The single Windows x64 run used Node 26.13.1 and TypeScript 6.0.3 and loaded both revisions directly from source. Counts cover reads of the fixture's root tsconfig and TypeScript's `beforeProgram` events. Time covers the bulk fix call, including formatting where requested. Peak RSS covers the verifier process over its lifetime and excludes the formatter child.

| Scenario           | Revision   | Config reads | Programs | Time (ms) | Peak RSS (MiB) |
| ------------------ | ---------- | -----------: | -------: | --------: | -------------: |
| Clean              | `c07c71f5` |            1 |        2 |       320 |          217.2 |
| Clean              | `868d4b8b` |            1 |        2 |       292 |          217.6 |
| Formatted          | `c07c71f5` |            2 |        4 |       856 |          258.8 |
| Formatted          | `868d4b8b` |            2 |        4 |       861 |          252.0 |
| Earlier-file error | `c07c71f5` |            6 |       12 |     1,076 |          289.1 |
| Earlier-file error | `868d4b8b` |            4 |       10 |       820 |          286.7 |

Reusing the before-program across sibling trials saved two config reads and two program builds in the earlier-file split. The comparison checks every accepted ID, refusal reason, and resulting file text, including the required TS2322 diagnostic. The timing and memory values are observations from this machine.

## Version 0.11.0 development measurements

These figures come from [the large-project optimization work](https://github.com/loadwise-dev/loadwise/pull/1487) during 0.11.0 development. They were recorded on Windows x64 with Node 26.15.0, TypeScript 6.0.3 and the TypeScript 7.1.0-beta native compiler, with `LOADWISE_AGENT=0`. The OS file cache was warm and other work was running on the machine, so treat small differences as noise.

| Benchmark                                           | Runs                         | Median result                                                                       |
| --------------------------------------------------- | ---------------------------- | ----------------------------------------------------------------------------------- |
| `bench:scan`, 52 modules, 48 findings               | 9 fresh programs, 2 warmups  | Program creation 16.0 ms, rule analysis 171.8 ms, total 187.1 ms                    |
| `bench:scan -- --large`, 3,200 files, `--engine js` | 3 fresh processes per config | `tsconfig.json` 3.17 s, 351 MiB peak RSS; eight referenced projects 4.45 s, 357 MiB |
| `bench:scan -- --large --native`, 3,200 files       | 3 fresh processes per config | `tsconfig.json` 4.46 s, 290 MiB peak RSS; eight referenced projects 4.90 s, 292 MiB |
| `bench:traces`, 24,000 spans, 480 findings          | 12 rounds, 3 warmups         | Scan 9.9 ms, JSON parse and scan 35.6 ms                                            |
| `bench:traces -- --cache-lookups`, 720 findings     | 12 rounds, 3 warmups         | Scan 14.8 ms, JSON parse and scan 40.5 ms                                           |
| `bench:patterns`                                    | 12 pairs, 3 warmups          | See below                                                                           |
| `bench:security`, 12,000 same-name call sites       | 7 samples, 2 warmups         | Index and first lookup 1.93 ms, other lookups 0.01 ms                               |

Every large-fixture batch checked the 72 exact expected findings. Unlike the 0.6.0 run, the native engine was slower than the JavaScript engine on this machine: 1.4 times on the single project and 1.1 times on the eight referenced projects.

| Pattern                                        |               Slower form |             Faster form |
| ---------------------------------------------- | ------------------------: | ----------------------: |
| 300 customers and orders, per-customer queries | 0.422 ms (301 statements) | 0.377 ms (2 statements) |
| First matching order                           |                  0.544 ms |                0.001 ms |
| 12,000 membership lookups in 8,000 IDs         |                 45.811 ms |                0.429 ms |
| Collect 4,000 transformed IDs                  |                 11.186 ms |                0.012 ms |

The per-customer query gap is much smaller than in 0.6.0 because in-memory SQLite statements are cheap on this run. Over a network each of the 301 statements also pays a round trip.

### Real projects

These runs use the pinned corpus checkouts from `bench/corpus/manifest.json` with `LOADWISE_NO_CACHE=1`.

| Project and command       | JavaScript engine     | Native engine                                              |
| ------------------------- | --------------------- | ---------------------------------------------------------- |
| directus, `loadwise perf` | 22–25 s, 301 findings | 39–49 s, the same 301 findings                             |
| n8n, `loadwise perf`      | 187 s, 1,712 findings | 274 s, 1,556 findings (156 of the JavaScript ones missing) |

`loadwise check` shares TypeScript programs when at least two eligible source checkers run together. On n8n, performance, reliability, security and accessibility shared each of the eight JavaScript-engine programs in the batched source pass. That pass went from 551 s to 304 s with identical findings (performance 1,712, reliability 634, security 457, accessibility 137). Three rules had been searching every source file's full text with a regular expression or a fresh scan before checking whether the file could match. One rule walked every project caller before trying the direct callers. Sibling tsconfig discovery also repeated for each program.

The full 17-project corpus run (`npm run bench:corpus`) took 25 minutes before these changes. A separate timing run used the companion scorer changes with `npm run bench:corpus -- --concurrency 6 --heavy-concurrency 2` to schedule up to six light projects and two heavy projects at once. That schedule brought the run to 11 minutes with identical scores. The same schedule with the scan optimizations above took 7.3 minutes. [Scorer changes](https://github.com/loadwise-dev/loadwise/pull/1488)

## Version 0.6.0

Re-measured locally on Windows x64 with Node 26.13.1 and TypeScript 6.0.3, with `LOADWISE_AGENT=0`. The OS file cache was warm and other work was running on the machine, so treat small differences as noise.

| Benchmark                                           | Runs                         | Median result                                                                       |
| --------------------------------------------------- | ---------------------------- | ----------------------------------------------------------------------------------- |
| `bench:scan`, 52 modules, 48 findings               | 9 fresh programs, 2 warmups  | Program creation 127.8 ms, rule analysis 261.4 ms, total 376.0 ms                   |
| `bench:scan -- --large`, 3,200 files, `--engine js` | 3 fresh processes per config | `tsconfig.json` 3.96 s, 300 MiB peak RSS; eight referenced projects 5.72 s, 277 MiB |
| `bench:scan -- --large --native`, 3,200 files       | 3 fresh processes per config | `tsconfig.json` 2.34 s, 233 MiB peak RSS; eight referenced projects 2.56 s, 242 MiB |
| `bench:traces`, 24,000 spans, 480 findings          | 12 rounds, 3 warmups         | Scan 24.5 ms, JSON parse and scan 73.0 ms                                           |
| `bench:traces -- --cache-lookups`, 720 findings     | 12 rounds, 3 warmups         | Scan 15.9 ms, JSON parse and scan 41.8 ms                                           |
| `bench:patterns`                                    | 12 pairs, 3 warmups          | See below                                                                           |
| `bench:security`, 12,000 same-name call sites       | 7 samples, 2 warmups         | Index and first lookup 5.73 ms, other lookups 0.02 ms                               |

Every large-fixture batch checked the 72 exact expected findings across all 3,200 files. The trace runs checked complete result equality each round. The pattern benchmark compared results by hash each pair. The native engine was 1.7 times faster on the single project and 2.2 times faster on the eight referenced projects. These rows force each engine. The trace and pattern benchmarks no longer compare against a saved earlier implementation, so there is no before and after column for them.

| Pattern                                        |               Slower form |             Faster form |
| ---------------------------------------------- | ------------------------: | ----------------------: |
| 300 customers and orders, per-customer queries | 2.343 ms (301 statements) | 0.768 ms (2 statements) |
| First matching order                           |                  0.970 ms |                0.005 ms |
| 12,000 membership lookups in 8,000 IDs         |                 69.460 ms |                0.747 ms |
| Collect 4,000 transformed IDs                  |                 20.147 ms |                0.019 ms |

Not re-measured for 0.6.0: the VS Code, NestJS and TypeORM checkouts, the live PostgreSQL, MongoDB and Redis checks, the Python OpenTelemetry integration, the watch-mode timings and the ORM integration. They need external checkouts, services or tooling that this run did not have. The sections below still describe the versions they name.

## Version 0.3.0

The default TypeScript engine now checks once per compiler program whether Drizzle declarations are loaded. A project without them can skip Drizzle-specific rule traversal. A six-run alternating comparison on a 668-file TypeORM project measured 3.76 seconds median with the optimization disabled and 3.13 seconds with it enabled. The full findings matched in every pair. An additional 277-file Drizzle project retained all 66 findings in that comparison. The native engine continues checking Drizzle through its existing adapter.

## Version 0.2.1 review

| Workload                                                         | Comparison                                                                                                             | Local result                                                                                                                                                            |
| ---------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 3,200 JS/TS files in eight referenced projects, default compiler | Locally installed 0.2.0 archive vs 0.2.1, three fresh processes each in alternating order                              | Median 1.549 s to 1.043 s (33% shorter). All six complete reports matched, including the 72 diagnostic locations.                                                       |
| Watch on the same 3,200 files, one edited source                 | Same rules with recursive traversal or reuse of syntax candidates, eight measured edits per variant after four warmups | Median analysis 225 to 155 ms. Median edit-to-report time including the watcher debounce went from 572 to 539 ms. Each snapshot correctly added or cleared one finding. |
| 24,000 OTLP spans, 480 expected groups                           | In-memory scan, 12 paired samples after warmup                                                                         | Median 15.1 to 9.8 ms. On a second fixture with 720 findings including bound lookups, 34.0 to 23.5 ms. Complete results matched on every repetition.                    |

The default one-shot compiler now remembers file and directory existence for one run and shares the compiler library text across referenced configs. A separate instrumented scan on the 4,466-file VS Code checkout reduced physical directory probes from **71,651 to 3,408** and file probes from **33,101 to 6,417**. In the eight-project fixture, library snapshot sharing and probe reuse reduced reads from 3,737 to 3,296 and directory probes from 21,320 to 226. Watch mode uses TypeScript's live filesystem host and rechecks types against the current program on each edit. Its cache holds syntax candidates tied to the original source tree. Policies requiring block or import traversal use the full walk.

The trace reader validates each attribute value while reusing a recognized layout for consecutive non-database spans. Parsing JSON can dominate total time. Earlier parse-plus-scan trials on the same machine were nearly unchanged under different load. Compare the complete command on a representative export when budgeting CI time.

On VS Code, an instrumented run with the native compiler compared two traversals using the same rules. Walking the vendored SDK's node table and materializing candidates and parents created about 3.31 million JavaScript node objects, down from 8.15 million (59% fewer). In two runs per traversal, the Node process peak was 791–795 MiB with the new walk and 1,147–1,153 MiB with the recursive walk. Both produced the same 431 findings across 4,466 files. In one closely matched timing pair both took about 11.0 s. The memory measurements cover the Node process only. The Go compiler still parses the entire project. All 578,190 candidate node indices matched recursive traversal in exact order across the entire checkout. Targeted fixtures also cover decorators, TSX, optional chaining and JavaScript with JSDoc.

Maintained review fixtures cover unused lazy Prisma operations, mutations of a lookup collection inside a loop, guarded shared pools, invalid compiler option combinations, duplicate policy keys, customized scope fields, and mixed-case polyglot source extensions. The review also verified the six-library ORM integration with both engines. Focused examples measure these specific patterns. Production impact depends on the workload.

## Version 0.2.0

These CLI checks used the pinned checkouts described below, fresh Node processes and a warm OS file cache. Timing includes compiler startup, rule execution and JSON output. The 3,200-file fixture and VS Code native timings are medians of three consecutive runs. NestJS and TypeORM each have one reported timing in this series.

| Input                                | Files | Engine  |          Wall time | Candidates |
| ------------------------------------ | ----: | ------- | -----------------: | ---------: |
| VS Code 1.100.0, complete src config | 4,466 | Native  | 6.69 s (6.61–7.09) |        431 |
| NestJS framework                     | 1,180 | Native  |             0.86 s |         17 |
| TypeORM, original root config        | 3,267 | Default |             7.88 s |         62 |
| Generated mixed JS/TS backend        | 3,200 | Native  | 0.84 s (0.80–0.86) |         72 |

The default compiler also scanned the 4,466-file VS Code project and produced an identical full JSON report. One run took 23.56 s while the automated test suite was active.

The synthetic diagnostics matched the previous version exactly. In VS Code, the new Promise rule identified two file handles closed with separate awaits inside one `Promise.allSettled` array in a test's cleanup. Inspecting the source confirmed that an early rejection would skip the second close and the combinator. Whether the test should wait for both handles on a failure is a maintainer decision. The other 430 VS Code locations and all 79 NestJS/TypeORM locations matched the earlier results. [VS Code cleanup code](https://github.com/microsoft/vscode/blob/19e0f9e681ecb8e5c09d8784acaa601316ca4571/src/vs/platform/files/test/node/diskFileService.integrationTest.ts#L2038)

All **14** original NestJS membership sites were reviewed against the linked upstream sources. Every site actually contained repeated membership checks. Two stock implementations used very short lists (four provider keys, or zero to three security-header options). The remaining twelve depended on runtime cardinality. This inspection establishes no latency regression in NestJS. Those suggestions remain advisories under `--fail-on contract`. [Nest provider keys](https://github.com/nestjs/nest/blob/09b656cb8df02a5f6ae1d0c5f1a0f2fadf7bc43c/packages/core/scanner.ts#L830) · [Nest header options](https://github.com/nestjs/nest/blob/09b656cb8df02a5f6ae1d0c5f1a0f2fadf7bc43c/packages/core/security/security-headers.ts#L72)

The original native scan on VS Code used 97,564 requests across the JS/Go boundary. Checking async context before resolving symbols and batching up to 256 candidate identifiers reduced requests to 10,958 in an instrumented build with the ORM rules, before adding the Promise and sorting rules. In a separate six-process interleaved comparison on the same 22 original rules, the baseline median was 24.68 s and the optimized median was 9.92 s. All six JSON outputs matched. That series ran under concurrent local workload. Absolute results vary with system load and project shape. The native compiler still materializes the syntax trees in JS.

As of 0.2.0, the optional real-types integration checked TypeORM 0.3.28, Sequelize 6.37.7, Sequelize 7.0.0-alpha.47, Mongoose 8.19.1, Knex 3.1.0 and Kysely 0.28.8. The current pins are in `test/performance/integration/orms/package.json` and were not re-measured. Both compiler engines reported all 19 seeded findings at the same locations and left the control lines quiet. Separate fixtures used a generated Prisma 7.10.1 client, Drizzle 0.45.4 across PostgreSQL, MySQL and SQLite declarations, and `@types/pg` 8.23.1. A small SQLite check also ran an actual scoped Drizzle query against two tenants. These targeted checks measure behavior on known examples. They do not estimate precision for arbitrary applications.

The row-scope fixtures use different fields and authorization helpers in the same project, including `Invoice.organizationId` and `Workspace.workspace_id`. They cover incorrect field names, wrong helper provenance, and a run with row-scope checking disabled. In the SQLite test, Drizzle generated SQL for the physical column `org_id` while the checker recognized the public property `organizationId`.

## Version 0.1.0 real open-source projects

These are timed local runs against the repositories' own project configurations. The default engine uses the JavaScript TypeScript compiler. The optional native engine uses Microsoft's Go compiler through its 7.1 beta API. The scanner itself emitted no project files.

| Source tree                                              | Input files | Default |  Native | Result                                                    |
| -------------------------------------------------------- | ----------: | ------: | ------: | --------------------------------------------------------- |
| Visual Studio Code 1.100.0, complete `src/tsconfig.json` |       4,466 | 10.91 s | 10.20 s | 430 identical findings, including messages and locations  |
| TypeORM, commit `7a9009d299c1`, original root config     |       3,267 |  7.13 s |  TS5108 | 62 findings, identical across two successful default runs |
| NestJS 12.0.0 framework checkout, commit `27b0cb024d17`  |       1,180 |  6.18 s |  1.53 s | 17 identical findings                                     |

**VS Code** included 1,379,848 source lines and its test directories. Of 430 findings, 271 were under test directories. The release's seven configured type roots and Node types were installed from its lockfile. All relative imports resolved. Of 76 distinct external import specifiers, 49 lacked declarations in this source-only checkout. Type-dependent checks can miss calls using those imports. The final default process peaked at 1,994 MiB. The native process tree peaked at a sampled 2,340 MiB combined, with working sets sampled every 50 ms. Earlier runs on the same machine took 28.0 and 18.0 s, respectively. The 1,536 MiB default-engine heap trial failed; successful full runs used a 2,560 MiB ceiling. [VS Code source release](https://github.com/microsoft/vscode/tree/19e0f9e681ecb8e5c09d8784acaa601316ca4571)

**TypeORM** included 290,241 source lines. All 47 distinct external import specifiers resolved to declarations. The default engine peaked at 535 MiB. Its original config requests Node 10 module resolution, which the native compiler rejects. A clean snapshot preserved the local checkout. An example finding is the per-column array search in `AuroraMysqlDriver.findChangedColumns`. [TypeORM source revision](https://github.com/typeorm/typeorm/tree/7a9009d299c178b37adeb5369e5d6de6efd6d93d)

**NestJS** used installed dependencies and a clean local fork with one additional commit above upstream `09b656cb8df0`. The earlier eight-rule build reported 14 occurrences of the repeated array-membership pattern. All 14 locations also exist in the upstream files. Adding checks for loop copies and filtering only for existence brought the total to 17. For example, route comparison can search the right-hand list for every left-hand version. The useful tradeoff depends on typical list lengths and how frequently the path executes. [Upstream route comparison](https://github.com/nestjs/nest/blob/09b656cb8df02a5f6ae1d0c5f1a0f2fadf7bc43c/packages/core/router/route-conflict-detector.ts#L685)

## Version 0.1.0 synthetic project and edit latency

A generated backend contains 3,200 JavaScript and TypeScript files, 23,240 source lines and eight services with imports between models, handlers and queries. Each run checks all 72 expected diagnostic locations, including JavaScript clients typed only through JSDoc. Each timing launches a fresh process and includes compiler loading, project setup, rule evaluation and JSON output. The OS file cache was left warm. Peak RSS is the high-water mark of the CLI process.

The multi-project scanner shares parsed copies of the compiler's bundled declaration files across compatible compiler settings. It checks an overlapping source file under each config, where the same expression can resolve to different types. Source files follow the compiler's logical paths so differently resolved symlink aliases get checked.

| Final rule set, three fresh processes per cell | Default median | Native median |
| ---------------------------------------------- | -------------: | ------------: |
| All 3,200 files in one project                 |        2.234 s |       1.071 s |
| The same files in eight referenced projects    |        2.606 s |       1.270 s |

Both engines returned the 72 exact expected findings on all twelve runs. The workload includes many typed query sites and 72 deliberate per-item queries. `npm run bench:scan -- --large --native` runs the native variant.

To reproduce the corpus, run `npm run bench:scan -- --large` from the source folder. The small `npm run bench:scan` benchmark separates compiler setup and rule analysis. In an initial small workload of 52 app modules they took 91.4 ms and 4.4 ms respectively, excluding Node startup and compiler module loading.

In the final 22-rule watch test, six alternating edits added and cleared a finding in the 3,200-file project. Each complete snapshot contained the expected 72 or 73 findings. Edit-to-result time was a median of 344 ms (335–368 ms), including TypeScript's 250 ms event debounce. Initial watch startup was 5.53 s and peak RSS was 310 MiB.

The polyglot source checker separately scanned 756 real Python 3.12 standard-library files (production modules, tests excluded). It returned zero findings on four runs. With parsing-error validation enabled, its first check took 386 ms and three further runs had a 383 ms median including native process startup.

## Trace exports (0.2.1 and earlier)

The trace benchmark used 24,000 spans (11.1 MiB of JSON), including 4,800 eligible DB spans and 480 expected groups. It checked the complete output on every run. The optimized reader indexes attributes in one pass and reuses bounded operation-signature fingerprints.

| Local measurement             |  Before |   After |
| ----------------------------- | ------: | ------: |
| Inspect already-parsed export | 23.9 ms | 19.5 ms |
| Parse JSON string and inspect | 66.5 ms | 59.4 ms |

These are local medians from an interleaved run against the saved pre-optimization implementation. The trace numbers exclude process startup and disk I/O. Run `npm run bench:traces` to reproduce the workload, or add `-- --cache-lookups` for the 720-finding fixture with identical key reads.

## Application behavior (0.2.1 and earlier, SQLite part re-run in 0.6.0 above)

The application-pattern benchmark uses Node's in-memory SQLite, prepared statements and an index. Fetching one page of 300 customers and their orders took 301 statements with per-customer lookups and two with batching. Both variants returned equal, ordered results including customers with zero orders. The collection comparisons include the cost of building the lookup Set.

A separate integration check used Python 3.12, the OpenTelemetry SDK and its sqlite3 instrumentor. SQLite's trace callback recorded nine statements to build eight rows. The checker reported a group of eight repeated child lookups. The batched version made one statement, returned the same ordered rows and passed. Both legacy and stable OTel database attributes were exercised. The integration converted the SDK's OTLP protobuf message to OTLP JSON locally.

Run `npm run bench:patterns` to compare application code. Its output measures the example workload. It makes no prediction about network round-trips, production caches or real database latency.

## Live database checks (0.2.1 and earlier)

| Engine          | Measured outcome on isolated test data                                                                                                                                                                                                                                                                                        |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| PostgreSQL 18.0 | A sequential scan examined 20,000 rows for one match. Adding an index preserved the row and cleared the finding. An offset page walked 15,010 rows to return ten. Keyset pagination read ten and returned the same ten. The checker also found a 4,088 KiB disk sort.                                                         |
| MongoDB 8.2.3   | A collection scan examined 20,000 documents for one match. Indexing reduced that to one. Deep skip walked 15,010 index entries even though top-level documents examined was only ten. The keyset query returned the same documents and passed. A separate sort spilled 79 times and was detected.                             |
| Redis 7.2.16    | Python instrumentation captured a real `KEYS` operation. Incremental `SCAN` returned the same fixture key and passed. Eight default-redacted GETs produced a batching finding. Eight reads of a visible synthetic key produced a request-local reuse finding. One GET reused eight times returned the same values and passed. |

SQL Server, MySQL, MariaDB, DynamoDB, Cassandra and additional language/driver combinations are covered by contract fixtures only. The live database checks above establish a different level of evidence.
