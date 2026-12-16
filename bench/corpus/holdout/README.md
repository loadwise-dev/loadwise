# Independent checker evaluation

The [holdout manifest](manifest.json) pins 14 projects outside the [17-project development corpus](../manifest.json). It includes small server frameworks, utilities, frontend libraries, framework demos, and Python, Go and Ruby projects. The two sets measure different workloads. Report them separately.

Use this set after choosing a candidate on the development corpus. Record its revision and save the reports before investigating discrepancies. If a case informs a detector change, treat it as a regression example in future evaluations and reserve fresh examples for independent verification.

## Run locally

Build Loadwise first with `npm run build`. The preparation script fetches each exact commit into a fresh directory under the system temporary directory. It does not install dependencies or build the sampled projects. Use a separate, empty temporary directory for each preparation. Reuse clean checkouts for repeated measurements and choose a fresh report path for every scan.

From the repository root in PowerShell, run the following commands.

```powershell
node dist/scripts/prepare-corpus.js --holdout
$checkout = Join-Path ([System.IO.Path]::GetTempPath()) 'loadwise-holdout'
$reports = Join-Path ([System.IO.Path]::GetTempPath()) "holdout-$([guid]::NewGuid())"
node dist/scripts/score-corpus.js --holdout --corpus $checkout --concurrency 1 --save-reports $reports --json
node dist/scripts/audit-corpus-labels.js --holdout --from $reports
```

Replay the saved findings with `node dist/scripts/score-corpus.js --holdout --from <reports> --json`. The holdout has separate [labels](labels/) and no score snapshot. The scorer rejects `--strict`, `--write-scores` and `--scorecard` in this mode. It still reports incomplete runs and applies precision checks. A nonzero exit warrants inspecting the report, including `skipped`, `partial` and `belowFloor`.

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
