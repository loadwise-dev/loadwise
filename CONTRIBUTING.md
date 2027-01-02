# Contributing to Loadwise

Thanks for your interest in contributing to Loadwise.

This project follows the [Code of Conduct](CODE_OF_CONDUCT.md). By participating, you agree to uphold it.

## Prerequisites

- **Node.js 22.24+** and **npm**
- **Go 1.26 or newer**, to build the scan engine in `engine/`
- Install dependencies including the optional `@ast-grep/cli-<platform>` binary:

```sh
npm ci --include=optional
npm run build:engine
```

`npm run build` compiles TypeScript only, so build the engine again after you change Go code. The first engine build runs `scripts/go-engine/pin.mjs`, which fetches the pinned TypeScript Go compiler into `engine/` and applies the Loadwise patches. CI uses the Go version in `.github/workflows/go-engine.yml`. The [engine README](engine/README.md) covers the layout, the Go tests and the compiler pin.

After building the engine, run the Go formatting, vet and test checks from the repository root. The tests need the compiler checkout and the embedded PostgreSQL parser. `gofmt` should print no paths.

```sh
gofmt -s -l engine/cmd engine/internal
go -C engine vet -mod=readonly ./...
go -C engine test -mod=readonly -vet=off -count=1 -ldflags=-w ./...
```

The install configures Git hooks only in the primary checkout, with no effective `core.hooksPath` and no files except Git’s `.sample` templates in the default hooks directory. It sets `core.hooksPath` to `hooks` in the shared local Git config, so linked worktrees inherit the setting unless they have a worktree-specific override. The pre-commit hook formats and lints staged files. If you installed with scripts disabled, run `npm run prepare` from the primary checkout to enable the hook under the same conditions.

## Development Loop

Build the TypeScript sources and run a targeted test while iterating. The build emits `.js` files under `dist/`, mirroring the source folders.

```sh
npm run build
node --import ./dist/test/manual-session.js --test dist/test/shared/fix-resilience.test.js
```

Run `npm run pack:smoke` after changing CLI commands or packaging. It installs the tarball in a temporary consumer project and uses the npm launcher behind `npx` offline to check command output and exit codes. Add an installed example for every new command in `scripts/pack-commands.ts` or the matching `scripts/pack-*-smoke.ts` module. The smoke test checks the command registry and installed help for missing examples. Keep network calls and editor changes out of the consumer tests.

The property-based fuzz tests use [fast-check](https://fast-check.dev) and live in `test/shared/fuzz-properties.test.ts`. Run them with `node --import ./dist/test/manual-session.js --test dist/test/shared/fuzz-properties.test.js`. A failure prints the seed and a shrunk counterexample; turn the counterexample into a plain regression test.

After the root build, run the language server tests. The desktop extension under `editor/` has a separate lockfile, build and test suite. Install its optional bundler and run its tests from the repository root.

```sh
node --import ./dist/test/manual-session.js --test dist/test/editor/*.test.js
npm ci --prefer-offline --prefix editor --include=optional --ignore-scripts
npm test --prefix editor
```

For a packaging change, also run `npm run editor:package` and verify the generated VSIX on the target platform.

Open this repository folder as a trusted workspace in VS Code or Grok Build (formerly Cursor) and enable the recommended Prettier extension; `.vscode/settings.json` formats supported files on save. Run `npm run format` to format files, `npm run lint` for correctness checks, or `npm run check` to verify formatting, lint and tests together.

The repository's **Loadwise: watch** task uses the self-scan configuration below. Build both the engine (`npm run build:engine`) and the CLI (`npm run build`) first. If automatic tasks are allowed, the task opens **Problems** and watches source files when you open the folder. To start or restart it manually, use **Terminal → Run Task → Loadwise: watch**.

After building, run `npm run selfscan` for a read-only project check. It runs `node dist/bin/loadwise.js check . --config scripts/self-scan/loadwise.config.json` and leaves the baseline intact. That config excludes vendored files, tests, examples and benchmark workloads so they keep their intended behavior. `node dist/bin/loadwise.js perf -p examples` scans the bundled examples.

Baseline fingerprints come from the text of each finding's line, so a refactor that rewrites a baselined line moves its fingerprint. After verifying a moved fingerprint or confirming that a finding is gone, run `npm run selfscan:baseline` to rewrite `scripts/self-scan/loadwise-baseline.json`. Never use it to hide a new finding; fix the code instead. [scripts/self-scan/README.md](scripts/self-scan/README.md) records the current baseline audit.

### Workflow tests and Windows troubleshooting

Run `npm run test:workflows` with Bash installed. On Windows, the tests prefer `C:\Program Files\Git\bin\bash.exe` when available, then try `bash` on your PATH. Set `LOADWISE_TEST_BASH` to override both choices, for example if Git for Windows is installed elsewhere. Verify the executable first.

```powershell
$env:LOADWISE_TEST_BASH = 'C:\Program Files\Git\bin\bash.exe'
& $env:LOADWISE_TEST_BASH --version
npm run test:workflows
```

A full Windows run isolates timing suites automatically. To reproduce a Windows CI failure, copy both numbers from the failing job name. The `check` workflow uses two Windows shards on scoped pull requests and four in the full matrix. Shard `2/2` runs a different set of files from `2/4`. This example runs shard `2/2` after the engine build above.

```powershell
npm run build
if ($LASTEXITCODE -ne 0) { throw 'TypeScript build failed' }
node dist/scripts/run-tests.js --ci-shard=2/2
```

File-link tests need a writable temporary directory on a filesystem that supports the requested link type. Windows symlink creation may require Developer Mode or a user with link privileges. Record blocked and skipped tests separately, then repeat them on a capable runner. Keep the CI requirements intact.

## Source conventions

The scan engine, its rules and nearly every command are Go, in `engine/`. The launcher, `perf db`, the Node `scan()` API, the GitHub Action runner and the editor extension are TypeScript or JavaScript. `npm run build` compiles them to ES modules (`.js`) under `dist/`. `npm test` builds first and `npm run typecheck` checks without emitting. Import with the runtime extension (`.js` or `.cjs`). The compiler runs in `strict` mode. Format Go with `gofmt -s` and check it with `go vet`.

Run `npm run test:unit` for the isolated unit suites. To rerun just those tests after a build, use `node dist/scripts/run-tests.js --unit`. The full `npm test` command includes the unit suites and integration tests.

- On a busy machine, reduce `LOADWISE_TEST_CONCURRENCY` to run fewer test files at once. It accepts whole numbers from 1 to 16. The default is the available CPU count minus 2, bounded between 8 and 16.
- `LOADWISE_TEST_HEAP_MB` sets the old-space limit for each Node.js test process. It defaults to 4096 MB. An existing heap limit in `NODE_OPTIONS` takes precedence.
- The runner sets a 15-minute timeout so a hung test fails by name. Use `LOADWISE_TEST_TIMEOUT_MS` or `--test-timeout` to change it. Tests waiting for an event have a separate 2-minute deadline. On a slow machine, set `LOADWISE_TEST_DEADLINE_SCALE` to a positive multiplier such as `2.5`.
- A `node_modules` folder above the temporary directory lets test projects resolve packages that CI does not have. The environment check reports it as a skipped test, and `LOADWISE_STRICT_TEST_ENV=1` makes it fail instead.

The `coverage` workflow measures statement coverage nightly at 04:17 UTC, on manual dispatch and on pull requests changing `.github/workflows/coverage.yml` or `scripts/merge-coverage.ts`. Its `coverage total` job reports the merged result and fails below 80%. The `go coverage` job reports the Go engine's coverage without a minimum; on a pull request it measures one package, because `go-engine` already runs every Go test. The separate `CI passed` check excludes this workflow.

- Write ES `import`/`export`, with imports at the top of the file. Oxlint rejects `require()`. Where startup cost forbids a top-level import, load lazily in an async function with `await import()`. `bin/go-check.ts` imports only `node:` built-ins and small modules, so that a scan starts quickly.
- No `any` and no `as` assertions (`as const` is fine) in new code. Narrow with type guards, give a function a precise type, or use overloads. A deliberate exception needs a lint-disable comment that says why.
- Types shared by two or more files live in the `types/` folder of their area (`lib/performance/types/`, `lib/shared/types/`, `test/types/`), one topic per file. Cross-pillar types are in `lib/shared/types.ts`. A type used by one file stays in that file.
- TypeScript comments wrap at 100 columns, and Prettier formats the TypeScript and documentation files.

## Where files belong

The [repository map](docs/repository-map.md) lists where the CLI entry points, each checker, shared analysis, tests, fixtures, benchmarks, integrations and docs live, with the guidance file for each.

- Write detection rules in Go. Checkers live in `engine/internal/rules/<perf|rel|maint|sec|a11y>/`, one package per topic, with the Go tests next to the code. Shared analysis is in `engine/internal/shared/` and `engine/internal/analyzers/`. A rule package is linked into the engine by a `unit_*.go` file in `engine/internal/registry/`.
- Write automatic edits in `engine/internal/finish/sitefix/` (`source/` for performance, reliability, security and accessibility, `maint/` for maintainability).
- Rule ids, impact levels, descriptions and examples are in `engine/internal/ruledata/`; the engine and the TypeScript parts read the same files. `npm run gen:engine-data` refreshes the other tables the engine embeds.
- Keep a helper next to its callers. Use `engine/internal/shared/` when multiple checkers share the same behavior. Keep checker-specific policy in the checker.
- Put TypeScript tests under `test/<checker>/` in the closest matching topic. They run the built CLI and engine. If a regular test falls outside the existing patterns, update `scripts/test-files.ts`.

## Benchmarks

For everyday development, use the focused regression tests above and run `npm run check` before submitting a change. Benchmarks run locally when a change raises a specific question.

| Question                                                        | Local command                                                                                                                                                                                                            |
| --------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Did a rule change affect a reviewed upstream location?          | Run `npm run bench:holdout -- --strict` on the cached pinned files. Add `--fetch` when hydrating a new manifest.                                                                                                         |
| Did the rule miss a known bug or mishandle a specialized input? | Use `npm run bench:recall -- --case <id>` for a known bug, or `npm run bench:evidence` for migrations, API contracts and query plans.                                                                                    |
| How did accuracy change across projects?                        | Start with `npm run bench:corpus -- --rules <rule-id>`, which scans only the repositories with labels for that rule, with only its checker. Use the full corpus for broad detector changes or a release accuracy review. |
| Did the scanner slow down?                                      | Use `npm run bench:scan` for the scanner. Add `-- --large` for the 3,200-file workload.                                                                                                                                  |
| Do automatic fixes keep real projects compiling?                | Run `npm run bench:fix-sweep -- --repos juice-shop` after changing a fix builder. Use the full corpus before a release.                                                                                                  |

The per-rule detection set, which CI runs as `npm run bench:detection -- --expected bench/detection/known-failures.json`, reads `bench/detection/manifest*.json` and `known-failures.json` together with every file in `bench/detection/manifest.d/` and `bench/detection/known-failures.d/`. A pull request that adds a rule, projects or detection cases puts its entries in new fragment files named after the change, such as `manifest.d/cors-framework-coverage.json` (`{ "rules": [...] }`, the shape of a manifest) and `known-failures.d/cors-framework-coverage.json` (`{ "failures": [], "inventory": {...} }`), instead of editing the shared files, so open pull requests do not conflict there. A fragment may also extend a rule another file lists: a manifest entry with the same `ruleId` and `pillar` (and `highImpact`, if given) adds its `projects`, and an inventory entry adds its `expect` and `clean` cases. Files load in sorted name order, and a project, case or known failure listed twice fails the run, so removing or changing an existing case edits the file that holds it.

The pinned checker accuracy workflow measures the full corpus monthly and on manual dispatch. Its artifacts contain candidate reports and a summary for review. It never promotes a snapshot. The OpenSSF Scorecard workflow runs independently.

Use clean pinned checkouts for strict runs and saved reports. Tracked changes and untracked files, including ignored files, invalidate the checkout. Strict replay checks a digest of the compiled CLI, the engine binary, scoring scripts, rule packs, lockfile and installed direct dependency manifests. Build from a clean output directory so stale files do not change the measured runtime.

Run `npm run bench:audit -- --from ../loadwise-candidate` after building to inspect mismatches without changing labels or scores. For each false positive, `preserveLines` lists detected labelled positives for the same rule in the same file. Check those lines before changing the detector. For misses, the audit shows contextual matches and nearby unassigned findings for manual review. Neither hint earns credit. Check partial coverage and revision warnings before comparing runs.

Choose a new directory outside the repository for each candidate. The scorer creates it and refuses to reuse an existing directory. For a full measurement, run `npm run bench:corpus -- --strict --save-reports ../loadwise-candidate --json`. Review every missing or partial checker, labelled regression, rule below the 80% floor, large count change and timing outlier. Compare precision and recall on matched coverage for each checker. Each needs at least 90% labelled precision. Use `--sample 20 --json` for a sample of unreviewed results per checker. Keep unreviewed examples separate from the measured rates.

Strict checks require every pinned checker run. The scheduled workflow uses `--strict --allow-partial` to accept parser exclusions already recorded in the reviewed baseline. Missing checkers, newly skipped files and narrower standalone coverage still fail. Reports without run metadata are for exploration.

Fix regressions and repeat the measurement before updating the public snapshot. Promote a reviewed candidate with `npm run bench:corpus -- --from ../loadwise-candidate --write-scores`. If the candidate still has parser exclusions, verify each one against the baseline and append `--allow-partial` to both the strict measurement and promotion commands. If the saved scores lack provenance, independently verify that the original checkout pins and checker engines match the candidate before adding `--reviewed-legacy-baseline` to the first promotion. After promotion succeeds, run `npm run bench:scorecard` to render the saved scores and labels.

The corpus expects pinned checkouts from `bench/corpus/manifest.json` under `../loadwise-corpus/<name>`; pass `--corpus <dir>` when they live elsewhere. Check the run's skipped-project list before interpreting results. The corpus run also prints the wall time of each repository and checker scan (`timings` with `--json`); add `--concurrency 1` when comparing them. The four largest repositories run one at a time after the others; on a machine with memory to spare, `--heavy-concurrency 2` runs them two at a time alongside the rest, which shortens a full run. A full run whose timings were recorded by `--write-scores` with the same scheduling prints `SLOWER` for any repository scan that took more than half again as long as recorded and at least 30 seconds more, so a slow detector shows up before it ships. The existing precision floor is 80% for default-level rules with at least ten reported findings, subject to the recorded exceptions. See [PERFORMANCE.md](PERFORMANCE.md) for the timing methodology.

`npm run bench:fix-sweep` copies the tracked files of each pinned checkout to a temporary directory, so the checkout is never edited. It scans the copy with `loadwise check`, applies `loadwise fix --all` and scans again. Each changed file is type-checked against its original text with the nearest `tsconfig.json` or `jsconfig.json`, and files without one are listed as not type-checked. The report lists applied fixes per rule, review-marked and refused fixes, and each new type error with its `file:line` and the rule whose hunk touched that line. A fix whose own finding is still reported afterwards is listed as `still reported after its fix`. It exits 1 when a fix adds a type error or a finding, and 2 when a repository cannot be swept. Each checker is fixed in its own run, so one checker that cannot run leaves the others' fixes in the report. Add `--no-verify-types` to bypass the fix command's own type check and surface edits it would refuse, and `--keep` to inspect the fixed copies. The corpus checkouts have no installed dependencies, so errors that need package types are out of reach.

The **scanner benchmark trends** workflow runs the scanner and pattern benchmarks weekly on main and on manual dispatch, and compares each run with the previous successful one on the same branch. One measurement note records a decision that is not repeated in CI: [bench/ci-apple-silicon.md](bench/ci-apple-silicon.md) covers the macOS jobs in full CI.

To repeat the optional six-package ORM declaration integration, run the commands below. The fixture typechecks the application, compares exact diagnostic locations and checks that clean controls stay quiet.

```sh
npm run build
npm run build:engine
npm --prefix test/performance/integration/orms install --ignore-scripts --omit=optional --no-audit --no-fund
npm --prefix test/performance/integration/orms run verify
```

The optional database tests start PostgreSQL 18, MySQL 8.4 and MongoDB 8 containers. With Docker running, install the drivers in the fixture project and run the suite explicitly from the repository root. The default `npm test` skips this suite.

```sh
npm run build
npm run build:engine
npm --prefix test/performance/integration/db/fixture-project ci --ignore-scripts --no-audit --no-fund
LOADWISE_DOCKER_TESTS=1 node dist/scripts/run-tests.js dist/test/performance/integration/db/db-docker.test.js
```

Earlier integration checks used PostgreSQL 18.0, MongoDB 8.2.3 and Redis 7.2.16: PostgreSQL and MongoDB each reported a scan of 20,000 records for one match, a deep page that walked 15,010 entries to return ten and a disk sort, and the indexed and keyset equivalents passed. Redis reported a real `KEYS` call, a batching finding for eight redacted `GET` reads and a request-local reuse finding for eight reads of a visible key.

### Check accuracy on independent projects

Run the [separate holdout corpus](bench/corpus/holdout/README.md) after fixing and testing a rule on the main corpus. Keep its results separate from the main scorecard. Record skipped checkers and partial coverage alongside the results. Once a holdout example guides a rule change, treat it as a regression case and reserve fresh examples for independent evaluation.

### Follow one corpus label

In the pinned Immich checkout, [`session.service.ts:59`](https://github.com/immich-app/immich/blob/08fe0470fa884e1cddd42e9a19539fbe618c44bc/server/src/services/session.service.ts#L59) calls `filter` only to test whether any update field is present. The resulting array never leaves that condition. The reviewer marked the finding as a true positive because an existence check can stop at the first defined value and needs no result array.

```json
{
  "pillar": "perf",
  "ruleId": "filter-for-existence",
  "file": "server/src/services/session.service.ts",
  "line": 59,
  "verdict": "tp",
  "note": "filter().length === 0 used only as an existence check"
}
```

The scorer joins review labels to default-level findings by checker, rule ID, repository-relative file and line. A matching `tp` counts toward precision and recall. A matching `fp` records a warning the reviewer judged incorrect. A `missed` label records an independently identified location that remains a recall miss until the checker reports it. A detection without an exact label stays unreviewed and contributes to neither precision nor recall.

When maintainability or reliability reports specific parser skips and the rest of the scan completes, the scorer excludes the findings and labels for those files. Partial maintainability scans also omit rules that depend on the whole project. Reliability scans with only verified standalone findings score `swallowed-error` alone. The report lists skipped files under `partial`, and saving these scores requires `--allow-partial`. Failed scans with unknown coverage are excluded entirely.

With the Immich checkout at the manifest pin, run `npm run bench:corpus -- --repos immich --concurrency 1` to scan just that repository and compare its results. Run `npm run bench:scorecard` to render saved measurements and current labels without scanning the checkout.

## Docs site

The [Mintlify](https://mintlify.com) docs site lives in `docs/`, configured by `docs/docs.json`. Its guide pages (`docs/*.mdx` and `docs/checkers/*.mdx`) are written from `README.md` and `CONTRIBUTING.md`, so a change to either needs the same change on the matching page. Each rule under `docs/rules/` is also a site page. `npm run docs:rules` writes the rule lists between the `{/* loadwise:rules:start ... */}` markers of the checker pages and updates the Rules tab and legacy rule redirects in `docs/docs.json` (`test/shared/site-docs.test.ts` enforces this). MDX rejects HTML comments and a bare `<` or `{` in prose, so escape them with a backslash, as `\<` and `\{`.

When moving a published rule page, keep a one-link Markdown alias at its old GitHub path. Start the alias with the `loadwise:rule-alias` marker and add its path to `docs/.mintignore` so Mintlify serves the redirect.

The site deploys from the `docs-live` branch, so it always describes the newest stable release. The release workflow moves that branch to each stable release, and docs merged to `main` go live with the next one. To correct the published docs sooner, merge the fix to `main` and cherry-pick it onto `docs-live`. The next release replaces the branch, so a fix made only there is lost.

Mintlify builds previews by itself only for pull requests that target `docs-live`. On a pull request to `main`, open the skipped **Mintlify Deployment** check and choose **Build preview** (needs write access). The `collapse-mintlify-preview` workflow collapses the comment Mintlify posts (marked outdated); expand it for the preview link.

## Before Opening a Pull Request

For a new rule or a large change, open an issue first so we can agree on the approach. Small fixes can go straight to a pull request. Report a vulnerability in Loadwise privately as [SECURITY.md](SECURITY.md) describes, not in an issue.

Use the [rule request form](https://github.com/loadwise-dev/loadwise/issues/new?template=rule-request.yml) to propose a rule or edit. The [rule and fix walkthrough](docs/contributing.mdx#walkthrough-from-a-rule-to-a-verified-fix) traces an existing finding through its detector, report, editor guidance and fix tests. Its [Validate one rule](docs/contributing.mdx#validate-one-rule) section lists the shortest checks for a single rule.

Run the full verification suite from the repository root:

```sh
npm run check
npm run bench:recall
```

`npm run check` runs Prettier format checks, `oxlint --deny-warnings`, `tsc -p tsconfig.json`, and the full Node test suite.

- Keep rules, autofixes, and `--help` docs in sync. Add a new rule page alongside that checker’s existing canonical pages, such as `docs/rules/performance/<rule-id>.md` for a performance rule. Copy a neighbouring canonical page for the frontmatter and sections, then run `npm run docs:rules` to refresh the rule index in `README.md` and the docs site (`test/shared/docs-sync.test.ts` enforces this).
- For a new rule, run `npm run build` and then `node dist/scripts/scaffold-rule.js --id example-rule --description "Describe what the rule checks." --impact low --checker maint` from the repository root. `--checker` is one of `perf`, `rel`, `maint`, `sec` or `a11y` (default `maint`); a security rule also needs `--cwe CWE-<number>`, which can be repeated. The scaffold inserts sorted registry and config schema entries, creates a canonical rule page, and adds a placeholder test (pending for maintainability, failing for the others), then prints the manual steps that remain, including the Go detector and the generated engine tables. Implement the detector, fill in the fixtures, and run `npm run docs:rules` to refresh the indexes.
- Cover every well-known library in the rule's domain, not just one. A database rule covers the ORMs, ODMs and drivers (Prisma, TypeORM, Sequelize, Drizzle, MikroORM, Mongoose, Knex, Kysely, and `pg`, `mysql2` and `mongodb` where they apply); an HTTP rule covers the common clients and server frameworks; a frontend rule covers React, Vue, Angular, Svelte and Solid. List the covered libraries on the rule page. Leave a library out only when its API makes the check unsound or the problem cannot occur there (Prisma returns plain objects, so it has no `lean()` equivalent), and say why on the rule page.
- For each detector or parser change, pair a small buggy example with its closest safe counterpart under `test/<checker>/`. When fixing a real report, reduce the original source to the smallest example that reproduces the mistake. Assert the rule ID and source location for the warning and check that the safe example has no warning from that rule. Keep these tests offline so they run in ordinary CI.
- For an autofix, use the CLI to apply the edit and rescan the file. Check that the finding clears, compare the original and fixed behavior on representative inputs and edge cases, and verify that a second fix leaves the file byte-for-byte identical.
- Insert a new rule id in sorted position in every rule registry list (`test/shared/registry-order.test.ts` enforces this), so parallel rule pull requests do not conflict.
- Keep commits small and focused: one logical change per commit (a rule, a fix, a refactor, a docs update), with its tests in the same commit, and a [Conventional Commits](https://www.conventionalcommits.org/) message such as `fix(rel): ...` or `feat(a11y): ...`. Don't mix unrelated changes, formatting sweeps or dependency updates into a feature commit. Each commit should build and pass its tests.
- Add a changelog fragment instead of editing `CHANGELOG.md`: one file `changes/<short-kebab-slug>.md` with `section: Added|Changed|Deprecated|Removed|Fixed|Security` in its frontmatter and the entry text as the body, written like a `CHANGELOG.md` bullet without the leading `- `. [changes/README.md](changes/README.md) has an example. This keeps open pull requests from conflicting over the same lines.
- Do not commit built `.js` / `.cjs` artifacts or `.tgz` archives (they are gitignored).

## Continuous integration

`CI passed` is the only check the `main` branch requires. It passes when every job in `.github/workflows/check.yml` succeeded or was skipped as the run's scope expects. A dedicated `build` job compiles `dist/` once and shares it with downstream test and benchmark jobs, and only the engine targets a job of the run uses are built. Docs-only and metadata-only changes (on both pull requests and `main` pushes) run formatting, lint, workflow tests and docs-sync tests without running the full suite.

GitHub runs a limited number of jobs at once, so a pull request runs only what its changes can affect, and the rest runs after the merge:

| Workflow                 | Pull request                                                                                                                                                                                                                                                                 | After the merge on `main`                                                                                                       |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `check`                  | Linux Node 24 in two shards, the Node 22 minimum smoke test, and the detection benchmark for detection changes. Windows in two shards for CI, packaging, editor, launcher, script and path or process code; VSIX for linux-x64 and win32-x64 when the editor's inputs change | Also the Node 22 shards, four Windows shards, the Windows smoke test, every VSIX target and the platform-sensitive macOS suites |
| `go-engine`              | `go vet` and the Go tests; the six double builds only when the build scripts, the compiler pin and patches, `go.mod`, `go.sum` or the workflow change                                                                                                                        | Everything                                                                                                                      |
| `go-engine-platforms`    | Windows tests, cross-system vet and race tests, only for files that behave differently per system                                                                                                                                                                            | Also the macOS tests, for every engine change                                                                                   |
| `install smoke`          | Linux and Windows, only when a file that decides installation changes                                                                                                                                                                                                        | Also macOS, for the wider paths                                                                                                 |
| `go-engine-cpu`          | The CPU budget for engine changes; the small-machine jobs when the workflow changes                                                                                                                                                                                          | Both                                                                                                                            |
| `composite action smoke` | When the Action, its build or its reporting code changes                                                                                                                                                                                                                     | Also for engine changes                                                                                                         |

To get the full `check` matrix on a pull request, including full macOS shards and every VSIX, add the `full-ci` label and re-run all jobs. The label does not reach the other workflows: run `go-engine-platforms`, `install smoke`, `go-engine-cpu`, `go-engine` or `composite action smoke` from the Actions tab on your branch. When hosted runners are busy (the run's first job waited more than three minutes for a runner), the tests run in the single `tests (serial)` job instead of the Linux shards.

After a merge, a running workflow finishes and only the newest commit waits behind it, and the large matrices run a few jobs at a time. A release refuses a commit whose newest `main` run of a path-filtered workflow, for that commit or an earlier one, failed, was cancelled or is still running. Fix it on `main`, re-run that run, or run the workflow by hand on `main`.

When enabled, a merge queue run (`merge_group`) selects jobs the way a pull request does, from its changes since the queue's base commit, and leaves macOS to the push to `main` that follows the merge.

A speed test compares two input sizes with `assertLinearTime` from `test/shared/linear-time.ts` instead of comparing elapsed time with a fixed number (`test/shared/timing-budgets.test.ts` enforces this). The test runner runs the suites that use it after the others, one at a time, so parallel suites do not distort the measurement. It keeps them with the other suites when a reporter, global-setup, coverage, `--test-shard` or `--test-rerun-failures` option is given or with `--test-isolation=none`. Windows uses compact patterns for long argument lists after splitting the timing suites.

A test waits for the event it checks, such as a file, a message or a diagnostic, with a polling loop or the `until` helper in `test/editor/lsp-client.ts`, never with a fixed sleep, and never asserts on elapsed wall-clock time; `test/shared/timing-budgets.test.ts` enforces both and lists the few reasoned exceptions per file. The `stress` workflow runs every test shard on Linux, Windows and macOS under full CPU load each week and opens a "Flaky tests found by the stress run" issue for any failure; run it from the Actions tab to check a timing-sensitive change.

## Pull request scope and conflicts

Keep a pull request to one or two rules. A refactor that touches many rules or shared code goes in its own pull request, so it can be reviewed and reverted on its own.

Split larger work into independently reviewable PRs. Base independent branches on `main`. Stack a PR on another branch when it needs an unmerged prerequisite, and name the prerequisite in the description.

When branches touch the same behavior, coordinate the order of edits. Resolve overlapping source and test changes together to preserve both intended behaviors. For rule index conflicts, reconcile the rule pages and sorted registries, then run `npm run docs:rules`. Keep each PR's changelog fragment. Review the resulting diff against its base and rerun the affected tests.

## Automatic AI review

When GitHub requests the `check` workflow for a ready pull request from this repository, `ai-review-rotation` checks the latest commit. Follow-up pushes need no manual label. The rotation asks CodeRabbit, Sourcery or Revix one at a time, as configured in `.github/scripts/ai-review-rotation.mjs`.

CodeRabbit needs at least 10 stars on the base repository. If the star count is missing, the rotation skips CodeRabbit. A monthly quota notice from Sourcery or a daily quota notice from Revix lets the next scheduled check move on without waiting for the full timeout.

Mintlify and Dependabot pull requests participate in the rotation through `REVIEWED_BOT_AUTHORS`. Other bots are excluded. CodeRabbit is not asked on bot-authored pull requests, because it refuses them without a bot review seat.

The first reviewer rotates with the PR number over the enabled reviewers, except that reviewers which failed or timed out on the PR's previous commit move to the end of the order. The workflow waits about 75 seconds before asking the first reviewer and stops without posting if a newer push arrived meanwhile, so two quick pushes use one reviewer request. Once the request is saved, the job exits. A scheduled job checks open PRs every five minutes and resumes only a running review of the current commit. Each reviewer has 15 minutes. A failed request, quota limit or timeout moves the rotation to the next reviewer. GitHub can delay a scheduled check, so a response or handoff may take longer to appear. The original 65-minute budget covers all attempts. A delayed check can record a result after the deadline but cannot ask another reviewer. A new check event can restart a stale rotation.

A PR status comment records the commit and each attempt. A resumed rotation waits for an outstanding request instead of sending it again. A duplicate event for a reviewed commit posts nothing. That one comment is edited in place for each new commit and collapsed (marked outdated) once the commit is reviewed; a deferred or exhausted status stays expanded. The job summary repeats the status. The workflow adds `ai-review:coderabbit` or `sourcery-review` to request CodeRabbit or Sourcery. It requests Revix by comment and tries to delete that comment after the attempt.

Rotations queue per PR. A delayed event cannot cancel a newer review. The workflow checks the head before queuing and again when the job starts. A run for an older commit stops as soon as it sees the new head. A completed review ends the rotation. A review submitted for that commit can count from the time GitHub requested the check, including a manual review posted while the rotation waited for a runner. A completed review carries a summary, a new top-level inline comment, an explicit review verdict, or a provider completion signal. Dismissed review records are excluded. GitHub reads have a 20-second deadline. A blank review's comment lookup stops at the first top-level comment, and an initially empty result is rechecked on later polls until the reviewer times out. The rotation waits before asking another reviewer while those comments may still become visible.

A slow reviewer can still post after its timeout, so the PR may receive two reviews. A reviewer that could not be asked at all is skipped at once. When every reviewer hit its quota or posted nothing in time, the commit is marked deferred in the PR comment and the job summary, listing each reviewer and why. A deferred job passes without claiming a completed review. To retry a deferred or exhausted rotation, re-run it from the Actions tab or comment a reviewer's command. A GitHub API error, a bad `REVIEWERS` list, or a reviewer that could not be asked when no other reviewer then completes the review fails the job. Manual commands for the enabled reviewers (`@coderabbitai review`, `@sourcery-ai review`, `@revix-ai-review review`) keep working. Qodo (`/agentic_review`) and Greptile (`@greptileai`) answer only once their plans apply.

To add a reviewer, append an entry to `REVIEWERS` and turn off the tool's own auto review. To switch one off, set `enabled: false`. Qodo is disabled until the repository has the 200 stars its free open-source plan requires. Greptile is disabled until the repository has the 50 stars its open-source program requires. Enable each in the list once the repository qualifies.

Settings the repository files cannot hold (a portal setting is not overridden by a missing file):

- Sourcery has no repository config file. In its dashboard (Review Settings, Labels filter) allow only the `sourcery-review` label, so it stops reviewing every PR on open and every push.
- Qodo's portal "Code review trigger" must not be set to run on every PR, because it would run alongside `.pr_agent.toml`.
- In Revix's repository settings, disable **Use organization settings**, **Automatic reviews**, **Generate descriptions**, and **Status emoji in title**, and leave **Auto-approve** off. The rotation requests reviews with `@revix-ai-review review`. If Revix reports a free-tier cooldown, the rotation tries the next reviewer.
- For reviewers that ignore `github-actions[bot]`, set the repository Actions secret `AI_REVIEW_TRIGGER_TOKEN`. To send requests as a user, use a fine-grained personal access token limited to this repository with **Pull requests** set to **Read and write**. Renew it before expiry. The workflow uses this credential to manage request labels and comments. The status comment still comes from GitHub Actions. Without the secret, requests also come from GitHub Actions.

To verify Revix, watch a ready PR when the rotation reaches Revix. Leave the request to the workflow. Check the author of the temporary command comment before the workflow removes it. An acknowledgement only means the request was received. Look for a completed `Revix Review` check with a successful conclusion on the PR head or a qualifying submitted review, then confirm the rotation records Revix for that commit. A green workflow alone can also mean the review was deferred.

## Review comments

Loadwise is precision-first: a false alarm costs more than a missed detection. These block a merge until fixed: false positives, crashes, wrong output, wrong fixes, and docs that misstate behavior. A missed case (recall widening) or a new syntax family does not block. Reply to it, open an issue or a tracked follow-up, and resolve the thread.

## Releasing (maintainers)

Before updating demonstrations, rerun the documented commands on the release build and record `loadwise --version` and the `engine` from `loadwise perf --json`. Compare the screenshots, browser sample, README and Quickstart against the new output. Keep historical versions visible until their corresponding samples are refreshed.

1. In a pull request, bump the root and editor package versions and their lockfiles, and verify the editor accepts the release version. Run `npm run docs:release`. It rewrites the install pins and the minimum Node.js version in the documentation, and adds the new minor line to `SECURITY.md`. It then lists every statement that still names an older release: re-verify each one on the new release and update it, or word it as history. CI and the release workflow fail until none is left. After the first stable release is live on npm, update the unsupported cutoff in `SECURITY.md` in a follow-up pull request. Keep any previous line still promised fixes.

   For the final release after a candidate, fetch the tags and rename the candidate's `## [X.Y.Z-rc.N] - date` heading to `## [X.Y.Z]` in `CHANGELOG.md` first. Otherwise the candidate's notes will be missing from the final version. Run `npm run changelog -- X.Y.Z` to fold in the fragments in `changes/`, move the `[Unreleased]` notes, and update the date and compare link.

   Run `npm run build` and `node scripts/go-engine/finish-data.mjs`. Commit `engine/internal/finish/data/finish-data.json` with the version updates. The engine reports the version embedded in this file.

   The Zed extension in `integrations/zed` has its own version, independent of the npm package. Bump `version` in `integrations/zed/extension.toml` (a patch bump for fixes) only when files under `integrations/zed` changed since the last release tag; leave it alone otherwise. The release workflow fails when those files changed and the manifest version did not.

   Run **go-engine** manually on the release branch and download the `go-engine-npm-packages` artifact. In a clean checkout of that exact commit, run `node scripts/go-engine/release-pins.mjs <path-to-engine-pins.json>` using the artifact's `engine-pins.json`. Commit `engine/release-pins.json`. The Action uses those hashes to select and verify its engine. Repeat for every version, including a stable release after an RC, and after any change to the engine or its build inputs. Run **install smoke** on the resulting branch commit and require it to pass before tagging. A tag does not run this workflow.

   Run the pin script in a clean checkout: it records a digest of the files under `engine/`, untracked ones included, and a tagged build fails when its binaries differ from the file.

   Check the trusted publisher on npmjs.com for `loadwise` and each of the six `@loadwise/engine-*` packages. All seven must name this repository and `release.yml`, with no environment. Resolve missing publishers before tagging.

2. After it merges, wait for `check`, `codeql` and `scorecard` to pass on the exact merge commit on `main`, and for the path-filtered runs listed under [Continuous integration](#continuous-integration) to finish green. Then create and push a signed tag `git tag -s vX.Y.Z` (using GPG or SSH signing) at that commit. The `release` workflow verifies that `main` CI passed on the commit, runs release-specific checks (`pack-smoke`, `verify` with `bench:recall`, and `editor-package`), and publishes directly to npm through Trusted Publishing (`npm publish --provenance` via GitHub OIDC, no manual staging approval required).
3. The workflow publishes the six `@loadwise/engine-*` packages first, verifies each published package against the artifacts from this run, and then publishes `loadwise`. The Action at the new tag works once the engine packages are live. A `-` in the version (for example `vX.Y.Z-rc.1`) publishes under the `next` dist-tag instead of `latest`.
4. The npm publication verifier waits up to 20 minutes per batch. After verification, the GitHub release job verifies and publishes the versioned VSIX editor packages and moves the `v0` Action tag for a stable `v0.x` release. For a stable release, a last job moves the `docs-live` branch, which publishes the docs of that version.

   If a job fails after npm publication, re-run the failed job in the original tag run. That run keeps the tag ref, so it signs the editor packages and attaches the attestation bundle. A manual **release** run with `release-tag` and the original `source-run-id` runs from the default branch and skips attestation, so it stops before publishing the GitHub release unless the tagged run already uploaded the bundle. Use it only to repair a release that the tagged run signed. It checks the published npm tarball and the release tag against the original run, then reuses its verified editor artifacts. The original tarball and editor artifacts must still be available. An existing VSIX asset is reused only when its digest matches the selected run.

5. If a package version is already published on npm after a partial failure, do not republish that exact version; fix forward or resume verification from the existing artifacts.
6. After the GitHub release, the **Sentry release** workflow records the published version and associates its commit range when a previous release is available. Eligible tag pushes and resumed releases use the source maps from the original tag run. Source-map preparation has its own job and can fail without blocking npm or GitHub publication. If the map artifact is missing, Sentry still associates the verified release and reports that symbols were unavailable. To upload symbols later, rerun **prepare Sentry source maps** in the original tag run when available, then retry **Sentry release** in the release workflow.

   For a published tag whose npm `gitHead` matches the tag commit, run the standalone **Sentry release** workflow to backfill metadata and commits. This backfill skips source maps.

   When npm has no `gitHead`, run **release** manually from the default branch with `release-tag` and the original `source-run-id`. The resume verifies the public npm version against the original tarball and passes the verified commit and integrity to Sentry. It requires the original tarball and editor artifacts. Uploading symbols for releases with source maps requires the original tag run's map artifact.

### Signing an older release

A release published before signing existed has no `loadwise-<version>.sigstore.json` asset. Once per such release, run the **sign published release** workflow manually with `release-tag`. It checks every VSIX against the digest GitHub recorded and the npm tarball against the registry integrity, signs them with a custom predicate (not build provenance, since this workflow did not build them), and uploads the bundle. It stops without changes when the bundle already exists. [Verifying release signatures](docs/release-signatures.md)

### Editor registry preflight

The desktop extension is not published to the Visual Studio Marketplace or Open VSX. GitHub Releases is the only distribution channel, and `loadwise editor setup` installs from it. The preflight below is for a maintainer who later decides to publish to a registry. Before publishing, confirm access to the `loadwise` publisher or namespace and the `loadwise.loadwise` listing on each registry. Keep the same extension ID, license, description and repository link as the packaged extension. [Visual Studio Marketplace publishing](https://code.visualstudio.com/api/working-with-extensions/publishing-extension) · [Open VSX publishing](https://github.com/eclipse-openvsx/openvsx/wiki/Publishing-Extensions) · [Open VSX namespace access](https://github.com/eclipse-openvsx/openvsx/wiki/Namespace-Access)

Use GitHub CLI 2.75.0 or later (which includes asset digests in `gh release view --json assets`) and Python 3.11 or later to check the six assets from one verified GitHub release before any registry upload. Set `release_tag` to the release under review.

```sh
release_tag=v0.14.0
gh release view "$release_tag" --json tagName,isPrerelease,assets > editor-release.json
gh release download "$release_tag" --pattern '*.vsix' --dir editor-assets --clobber
python scripts/plan-editor-registry.py editor-release.json editor-assets
```

The preflight checks each archive's size and SHA-256 against GitHub, verifies the embedded ID, version, target and channel, and prints an ordered JSON plan. It runs offline after the download and has no registry credentials or upload step. A repeat on the same archives produces the same plan.

Keep stable and pre-release catalog versions distinct. The registry version is numeric `X.Y.Z`, and a pre-release VSIX also carries the editor package's pre-release marker. The existing build makes stable VSIX packages. Run the preflight with `--channel pre-release` only for a separately verified numeric editor release built with that marker and flagged as pre-release on GitHub. An npm release suffix such as `-rc.1` cannot serve as its editor catalog version. [VS Code pre-release versioning](https://code.visualstudio.com/api/working-with-extensions/publishing-extension#prerelease-extensions)

Once registry access is confirmed, have the maintainer review the plan and publish those exact archives using each registry's documented upload method. Record the registry, channel, version, target and archive digest for each successful upload. On a retry, check what exists for each target, skip uploads already verified against that record, and investigate a mismatch before continuing. Leave the GitHub release assets available.

Catalog install and update still require a live check in compatible editors. In disposable profiles, verify that the stable listing selects the correct native target and starts diagnostics on the quickstart fixture, that a stable update preserves activation, and that a separately published preview is offered through pre-release opt-in. Repeat for every supported OS and architecture and record the registry, editor version, selected target and result.

## Developer Certificate of Origin

Contributors certify that they have the right to submit their work under Loadwise's license by signing off commits under the [Developer Certificate of Origin (DCO) 1.1](https://developercertificate.org/). Pass `-s` when committing (`git commit -s`) to append a `Signed-off-by: Name <email>` trailer.

## License

By contributing, you agree that your contributions will be licensed under the [Apache License 2.0](LICENSE).
