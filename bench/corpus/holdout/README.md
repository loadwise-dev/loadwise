# Independent checker evaluation

The [holdout manifest](manifest.json) pins 25 projects outside the [development corpus](../manifest.json). It includes small server frameworks, utilities, frontend libraries, framework demos, and Python, Go and Ruby projects. The two sets measure different workloads. Report them separately.

The last 11 entries, from openstatus to chatwoot, are full applications added for 0.13.0. Their labels come from a deterministic stratified sample of the 0.12.3 default findings, judged by reviewers who took no part in detector tuning. That sample decided which rules 0.13.0 hides by default (see [False positives](../../../docs/false-positives.mdx)), so it is no longer blind. Confirm the next candidate on newly pinned projects.

Use this set after choosing a candidate on the development corpus. Record its revision and save the reports before investigating discrepancies. If a case informs a detector change, treat it as a regression example in future evaluations and reserve fresh examples for independent verification.

## Consultation budget

Each time someone looks at holdout scores, the result can steer a decision. After a few looks, the set stops measuring generalisation (adaptive overfitting). [`consultations.json`](consultations.json) is an append-only log of every scored holdout run, and `budget` (3) caps how many runs one pinned set may have.

- `score-corpus --holdout` requires `--holdout-purpose <text>`. Before scoring, it appends `{ date, purpose, build, manifestDigest }`. `build` is the Loadwise commit, and `manifestDigest` identifies the pinned set. A replay with `--from` counts too, because it shows the same scores.
- Once the runs for the current manifest exceed the budget, the scorer warns on stderr. From then on, quote the holdout numbers only as regression evidence. Pin fresh projects before the next decision and start a new count, which happens automatically when the manifest changes.
- Do not edit or remove entries. Commit the appended log with the change the consultation informed. Development-corpus runs and `audit-corpus-labels` are not logged.

## Run locally

Build Loadwise first with `npm run build`. The preparation script fetches each exact commit into a fresh directory under the system temporary directory. It does not install dependencies or build the sampled projects. Use a separate, empty temporary directory for each preparation. Reuse clean checkouts for repeated measurements and choose a fresh report path for every scan.

From the repository root in PowerShell, run the following commands.

```powershell
node dist/scripts/prepare-corpus.js --holdout
$checkout = Join-Path ([System.IO.Path]::GetTempPath()) 'loadwise-holdout'
$reports = Join-Path ([System.IO.Path]::GetTempPath()) "holdout-$([guid]::NewGuid())"
node dist/scripts/score-corpus.js --holdout --holdout-purpose '<why you are measuring>' --corpus $checkout --concurrency 1 --save-reports $reports --json
node dist/scripts/audit-corpus-labels.js --holdout --from $reports
```

Replay the saved findings with `node dist/scripts/score-corpus.js --holdout --holdout-purpose <text> --from <reports> --json`. The holdout has separate [labels](labels/) and no score snapshot. The scorer rejects `--strict`, `--write-scores` and `--scorecard` in this mode. It still reports incomplete runs and applies precision checks. A nonzero exit warrants inspecting the report, including `skipped`, `partial` and `belowFloor`.

## Interpret the results

The initial labels cover selected warning sites, including examples and test files. They are a small diagnostic sample selected from the release reports. They cannot establish general precision or recall. A positive label that appears only with `--include-contextual` counts as a miss in the default output. Check the audit's contextual reasons before deciding whether the default should change.

Inspect the saved per-checker coverage when a project lacks frontend sources or a supported source configuration. For example, Svelte RealWorld extends an absent generated SvelteKit configuration. Jekyll includes a front matter fixture named `dynamic_file.php`. Keep these coverage limits visible when comparing candidates.

## Supplemental source checks

Keep the original coverage results and run these checks separately on the pristine pins. The extra reports have different file and configuration scopes. Exclude them from the holdout totals.

Svelte RealWorld needs a generated configuration for the project scan. To inspect its checked-in sources without installing dependencies, copy just the source tree and package manifest to an empty temporary directory. Loadwise will use its package-based fallback. This loses SvelteKit aliases and generated types, so verify import-related findings against the original project.

```powershell
$supplement = New-Item -ItemType Directory -Path (Join-Path ([System.IO.Path]::GetTempPath()) "supplement-$([guid]::NewGuid())")
$source = New-Item -ItemType Directory -Path "$supplement/realworld"
Copy-Item -LiteralPath "$checkout/realworld/src" -Destination "$source/src" -Recurse
Copy-Item -LiteralPath "$checkout/realworld/package.json" -Destination $source
node dist/bin/loadwise.js check $source --json --include-contextual > "$supplement/realworld.json"
```

Jekyll has no root JavaScript configuration. Pass its five pinned JavaScript files directly to the reliability checker. These include bundled assets and test fixtures. Keep the separate maintainability exclusion for the PHP fixture.

```powershell
$files = @(git -C "$checkout/jekyll" ls-files '*.js' | ForEach-Object { Join-Path "$checkout/jekyll" $_ })
if ($files.Count -ne 5) { throw 'Check the pinned Jekyll file inventory before proceeding.' }
node dist/bin/loadwise.js rel @files --json --include-contextual > "$supplement/jekyll.json"
```

Flask and chi lack JavaScript and TypeScript files in these pins. Four accessibility runs have no frontend sources. These gaps remain visible in the scorer and do not add successful checks.

## Release gate

These tools check corpus evidence before a release. They read saved scorer reports, so they need no checkouts.

The scorer's `--json` output includes `intervals`, with repo-clustered 95% intervals for precision and recall per rule and per checker, and `ruleClusters`, with the per-repo counts behind them. Labels cluster by repository: sites in one repo often share one idiom. The interval is a Wilson interval on the effective sample size, which is `n` divided by the design effect between repos. With a single repo it falls back to plain Wilson, and `clusters: 1` says so. When every repo agrees completely (precision exactly 0 or 1), the observed between-repo variance is zero and says nothing about a dominant repo. In that case the effective size is capped at the number of repos times the smallest repo's site count, so 50 sites in one repo plus 1 in another count as 2.

- `npm run bench:rule-gate -- --from <dev-reports> [--holdout-from <holdout-reports> --holdout-purpose <text>] [--json]` replays `score-corpus --from` for the development reports, and `--holdout` for the holdout reports (logged as a consultation). It sums labelled default-output TPs and FPs per rule and prints precision with `n`, the number of repos, the plain Wilson 95% interval over the pooled sites and, for reference only, the repo-clustered 95% interval. It recommends showing a rule hidden by default with the same criterion and code that admit rules in `npm run bench:rule-admission` (the `criteria` in `bench/corpus/admission-pool.json`: `n >= 8` from at least two repos, precision of at least 60% and a Wilson lower bound of at least 35%). It recommends hiding a rule shown by default when the Wilson upper bound is below 20%, with the same minimum sites and repos. `--holdout-from` requires an explicit `--holdout-purpose`, and the scorer's stderr, including the over-budget warning, is shown. `insufficient-evidence` marks a rule with fewer than 8 labelled sites, a rule with sites from only one repo, or a rule whose point estimate crosses a threshold while its Wilson bound does not. Such a rule stays as it is until more labels arrive. Exit code 1 means a rule needs a change; 0 means none does.
- `npm run bench:precision-gap -- <dev-score.json> <holdout-score.json> [--json]` compares two saved `score-corpus --json` outputs, sorted by the largest gap. It marks a rule `overfit` when its development interval lies entirely above its holdout interval. This test is deliberately conservative: non-overlapping 95% intervals correspond to roughly p < 0.006, so read the gap column too, not just the verdict. A large gap means the development number should not be quoted for that rule.
- `npm run bench:corpus:coverage -- --timings <score-corpus --json output> [--keep-required <n>] [--ignore-singletons] [--json]` finds the smallest development subset that keeps every labelled `(rule, verdict)` and framework covered. See `bench/corpus/reviews/corpus-trim-0.13.md` for the 0.13 analysis.
