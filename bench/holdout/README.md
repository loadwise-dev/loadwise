# Pinned upstream holdout checks

The manifest records the full Git commit, source file, SHA-256 digest and expected outcome for each reviewed location. The runner scans a fresh snapshot of verified bytes without installing the projects' dependencies or executing their code. Existing checks default to the performance checker and JavaScript engine. A reviewed check can choose `perf`, `rel`, `sec`, `a11y` or `maint` in its `checker` field. The four source checkers accept `"engines": ["js", "native"]`. Maintainability runs once in a separate directory containing only its reviewed inputs.

The pinned checks currently cover performance, reliability and maintainability. Security and accessibility still need independent upstream positives and safe controls. Keep those examples outside the main corpus and record their expected outcomes before running the checker.

| Repository   | Reviewed example                                                 |
| ------------ | ---------------------------------------------------------------- |
| Next.js      | Response drain cleanup and a write failure propagated by a catch |
| Playwright   | Event waiter cleanup and a helper below the module size limit    |
| ESLint       | Instance-owned listener registry in a standalone JavaScript file |
| Node.js      | Close listener on a new socket in each stdio iteration           |
| React        | Flow listener adapter and explicit parser coverage accounting    |
| Sequelize    | Deliberate hook registry and SQL `findOne` as a Mongoose control |
| VS Code      | Event adapter lifetimes, module size and parameter counts        |
| VSCodium     | Build script that prepares and packages VS Code                  |
| Nest         | Hydrated Mongoose results returned by read-only routes           |
| Nest GraphQL | Pure field resolver that performs no per-parent I/O              |

> The scope is a small compatibility and accuracy check on specific source forms. The Flow and packaging rows report coverage. Source diagnostics on these examples are evaluated independently of the main corpus precision and recall totals.

Build Loadwise, then hydrate and evaluate the holdout.

```sh
npm run build
npm run bench:holdout -- --fetch --ci
```

Run `npm run bench:holdout` to replay using the local cache. The runner only makes network requests with `--fetch`, validates cached bytes on every run and exits 2 when evidence is missing, invalid or unscannable.

The runner counts primary findings at each pinned file, line and rule. Contextual findings do not count toward the expected total. Ordinary mode reports all outcomes. `--ci` exits 1 for new mismatches. If a check specifies a `baseline` count, `--ci` tolerates that exact count at the pinned location and `--strict` rejects it. A repaired location passes immediately. The current manifest has no such allowances, so both modes enforce the same expected counts. An unavailable engine or partial scan exits 2 and records incomplete coverage for the checker and engine. Add `--json` to obtain the observed outcomes and finding IDs.

When a location informs a rule change, mark its check with `"purpose": "regression"`, remove any repaired baseline allowance and add a small regression test to the ordinary suite. Mark examples used during development with `"purpose": "tuning"`. The JSON `holdout` counts include only independent checks, with one observation per selected engine. The Node.js socket location and the two Sequelize hook registrations now serve as regressions.

When refreshing a pin, review the new upstream source and record the expected behavior before running Loadwise. Update the commit, hash, and line anchor together. Each manifest revision has its own cache directory, so `--fetch` can load new evidence while previous runs remain reproducible.
