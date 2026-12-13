---
section: Fixed
---

- A project checked out below a folder named `vendor` is scanned by the performance checker again; only a `vendor/` folder inside the project is skipped as vendored code.
- A project checked out below a folder named `bench` or `benchmarks` no longer has its per-item query findings labelled as benchmark code; the folder is matched from the repository root.
- Performance findings after a U+2028, U+2029 or lone carriage return in a file now carry the line and column that site fixes, finding ids, Git changed lines and editors use.
- `perf --watch`, `rel --watch` and `a11y --watch` in a terminal print only the invoked checker's findings, as the one-shot commands do; the editor's watcher still shows every checker.
- In watch mode a rule that fails on one file skips that file and lists it under `skippedFiles` instead of dropping the whole refresh.
- Flag and input mistakes of the source checkers (`--fix --json`, `--comments` without `--fix`, `--online` without the security checker, an unparsable polyglot file, a folder passed as a source file, and more) exit 2 without the crash-report prompt. A folder passed as a source file now says to pass it with `-p`.
- `--fix` without a terminal exits 0 when there is nothing to fix.
- A fix builder module that fails to load removes only its own rules' fixes and the warning names it; the other rules keep their generated fixes.
- Generated fixes whose builder asks for no explanatory comment no longer get the generic `Loadwise` comment.
- `perf db` reports a foreign key of a partitioned PostgreSQL table once, on the parent, with a `CREATE INDEX` fix that PostgreSQL accepts there (it cannot build concurrently on a partitioned parent).
- `perf db --measure` keeps its findings when one measurement fails, such as on a lock timeout: it adds a note and measures nothing more in that run.
- `check` with `--ignore jwt-weak-secret-literal`, or with that rule turned off in the config file, now reports the key as `hardcoded-secret` the way `loadwise sec` does, instead of reporting nothing.
- `perf db` finds the project's database driver from the project root inside the Git work tree, never from a `package.json` above it or in the home folder.
