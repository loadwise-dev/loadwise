---
section: Changed
---

- Performance, reliability and security now use a strict default. They show the rules that were right often enough on projects Loadwise was not tuned on. They also show known vulnerabilities in the exact locked version of a dependency, secrets in a known provider format, complete private keys, and streams in a request handler that crash the program when they fail (`stream-pipe-unhandled-error`). Rules you ask for by name, such as the migration and API contract rules, always show. See [Rules hidden by default](https://loadwise.mintlify.app/false-positives#rules-hidden-by-default) for the list and the exact conditions.
- Every other finding of these checkers is hidden. `--all-findings` lists it, and so does `loadwise agent triage --include-review-first`. To show a rule by default, set it to `"warn"` or `"error"` under `rules` in the Loadwise config. To show all unproven rules as in 0.12.3, set `"showUnprovenRules": true` in the config or `LOADWISE_SHOW_UNPROVEN_RULES=1` in the environment.
- Hidden findings never affect the exit code, even when you list them. In 0.12.3, `--include-contextual` made them fail the run. A rule set to `"error"` can fail the run, and one set to `"warn"` cannot.
- The strict default does not apply to accessibility and maintainability; `node-callback-api` stays hidden by default.
- A rate limiter on a path prefix (`app.use('/api/auth', limiter)`) now covers routers mounted at or below that prefix.
