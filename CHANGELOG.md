# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.10.4] - 2026-12-07

### Changed

- GOVERNANCE.md now records that the co-maintainer holds GitHub owner and npm maintainer access, so either maintainer can publish a release without the other.

### Fixed

- The pre-commit framework example pins the `v0.10.3` tag instead of telling you to wait for `v0.10.0`, and the GitHub Action examples use `actions/checkout@v7`.
- Performance rule `node-event-listener-leak` now keeps the finding when a `throw` in an effect's node-destroy loop can skip the `destroy()` call, and when a compound assignment such as `ref.value &&= other`, `||=` or `??=` can swap the stored ref read by the unmount cleanup.
- Security rules `path-traversal`, `ssrf-request-url` and `open-redirect` no longer trust a `const` allowlist array or `Set` (`ALLOWED.includes(value) ? value : 'default'`, `if (!ALLOWED.has(value)) return`) once its own file aliases it, passes it to a function, writes it through an index or `length`, or changes it with a method such as `push` or `add`. Reads such as `map`, `for…of`, spreading or `length` keep the list trusted, and so do exporting it and a top-level list in a CommonJS file. A list imported from another file now counts as an allowlist too, under the same rules for its declaring file.
- Performance rule `reduce-copy-accumulator` treats a direct alias such as `const other = fn` (or `let`/`var`) as a rename, so calls made through the alias can no longer make the finding wrongly contextual.
- Security rule `ssrf-request-url` now treats a bracket write with a literal key (`url['href'] = req.query.url`, `url['host'] = …`) like the matching property write when it decides whether a `const` `URL` has a fixed origin, so request data written that way after the fixed `protocol` and `host` is reported, and fixed values written that way still keep the request quiet. A write through a key that is not a literal (`url[key] = …`) now keeps the finding.

### Security

- The Zed extension (0.2.2) builds with `serde_json` 1.0.157, fixing RUSTSEC-2026-0650 and RUSTSEC-2026-0649. The extension parses the opened project's `package.json` and its registered `server.json`, so before this fix a crafted file in an untrusted project could overflow the extension's stack and crash it.

## [0.10.3] - 2026-12-06

### Added

- Docs home page has a step viewer with Previous and Next buttons that walks through the four-step CLI workflow, one screenshot at a time.

### Changed

- CI measures statement coverage of the test suite on pushes to main and weekly, merges the shard reports and fails below 80%. The total is in the job summary of the `coverage` workflow.
- The README demo is now four still images instead of an auto-advancing GIF, so readers move through the steps at their own pace. The first step shows by default and the other three open from a collapsed section.
- CI fails a commit that changes the package version while changelog fragments are still unfolded, on pull requests, in the merge queue and on main, so a fragment merged after the release fold is caught before the tag.
- The test guard now also rejects a fixed sleep of 20 ms or more outside a polling loop or `until`, with a per-file upper-bound allowlist for the waits that remain, and a weekly `stress` workflow runs the test shards on Linux, Windows and macOS under full CPU load and reports failing tests in one issue.

### Fixed

- Accessibility source analysis (JSX and inline Angular templates) now skips test files consistently with other checkers, and `a11y-iframe-missing-title` skips hidden `<iframe>` elements inside `<noscript>`.
- The agent edit hook gives the second check of each batch the same share of its time budget as the first, instead of half the remaining time. Two slow source checks no longer push the accessibility check and later checks so late that their feedback is lost on slow machines.
- On Windows, a git command that times out no longer leaves a process behind when git was stopped while starting a child: the cleanup now also stops children that have not started running yet, which Windows lists without an executable path.
- On Windows, a git command that times out now also stops the shell and tools it started when Git for Windows is installed in its `ucrt64` layout, as recent x64 releases are. Before, only processes under `ucrt64` were treated as part of the installation, so `sh.exe` and `sleep.exe` from `usr\bin` kept running.
- Maintainability rules `tsconfig-strict-disabled` and `stray-console` now exclude `example-*`/`sample-*` folders and helper modules imported only by CLI/script entrypoints.
- Performance rules `array-repeated-membership` and `reduce-copy-accumulator` now bound unchanged `.split('.')` arrays and resolve callers across sibling `tsconfig.json` / `jsconfig.json` programs (including CommonJS `require()` destructuring).
- Performance rules `orm-query-in-loop` and `service-query-in-loop` now resolve source-only MikroORM entity managers and Payload `BaseDatabaseAdapter` operations inside loops, including managers named through a namespace import or a local type alias.
- Performance rules `node-event-listener-leak` and `json-stringify-in-loop` now recognize ref-stored unmount aliases, effect-destroyed fresh nodes, `static readonly` literal lists, request-owned streams torn down via disconnect helpers, pre-throw logger diagnostics, and loop-local variables saved into per-item output records.
- `hooks/pre-commit.mjs` keeps retrying a Windows index replacement blocked by antivirus or the search indexer for up to 4 seconds with exponential backoff, instead of failing the commit after about a third of a second.
- Reliability rules `error-logged-without-stack` and `throw-non-error` now recognize literal non-zero `process.exitCode` failure exits and cloned error objects that spread an error and keep its `stack`, such as `{ ...error, stack: error.stack }`.
- Reliability rule `floating-promise` now recognizes promise-returning `fs-extra` and `fs/promises` methods even when `@types/fs-extra` or `@types/node` is absent and the return type degrades to `any`, including `fs-extra/esm`, `fs.promises`, inline `require(...)` receivers, and `.then()` or `.finally()` chains without a rejection callback.
- Security rule `express-cookie-auth-missing-csrf` now recognizes typed `Express`/`Router` parameters, block-body `asyncHandler` wrappers, and leading cookie-identity guards; `tls-verification-disabled` now preserves caller-option contextual status across read-only helper calls.
- Security rules `path-traversal` and `ssrf-request-url` now recognize path-safe literal allowlist ternaries and `URL` instances whose protocol and host/hostname+port are unconditionally rewritten to non-tainted values before the request.

## [0.10.2] - 2026-12-06

### Fixed

- File reads in exported CLI helpers now flag malformed JSON as a caller-contract review.
- Child process rule descriptions distinguish an unhandled spawn/fork error from an exec/execFile caller missing the error or waiting indefinitely for exit.
- Reliability rule `async-callback-unhandled-rejection` follows local helpers that already catch promise failures, including private function-valued class fields. Recovery paths with diagnostics are contextual and no longer offer a redundant callback wrapper.
- The promise-return rule preserves a downstream retry or fallback when adding an await would send the rejection to a recovering local catch.

## [0.10.1] - 2026-12-06

Tagged but not published to npm; these changes ship in 0.10.2.

### Changed

- Loadwise moved to github.com/loadwise-dev/loadwise; old URLs and `uses: IbrahimHafez1/loadwise@v0` keep working through GitHub redirects.
- SECURITY.md now supports only 0.10.x, since 0.10.0 is live on npm; 0.9.x no longer receives security fixes.

## [0.10.0] - 2026-12-06

### Added

- Preview a spelling fix for quoted JSX ARIA attributes and single quoted roles with one clear suggestion. Review the attribute value or role before applying.
- Preview a reviewed edit for a literal HTML language tag with an underscore between its language and region, such as `en_US`. The edit changes the separator to a hyphen and leaves the language and region for you to confirm.
- A repository map (`docs/repository-map.md`) shows where the CLI, each checker, shared analysis, tests, fixtures, benchmarks, integrations and docs live, and links the guidance for each.
- The contributing guide follows `array-repeated-membership` from its tests and recall case to its CLI output, with the shortest commands to validate one rule and the checks to run before a release.
- The AI coding agents guide walks through scanning a scope, reading the JSON findings and `_coverage`, previewing and applying one fix, and checking outcomes with `loadwise agent verify`.
- The README explains why to run Loadwise alongside an AI reviewer, with a cross-file query-in-loop example, and the commands guide opens with the everyday commands.
- A per-rule detection benchmark (`npm run bench:detection`) scores performance, reliability, maintainability, security and accessibility rules one by one on small projects under `bench/recall/cases/detection-*`. Each project marks real positives and look-alike negatives in source comments, where marker-shaped text in strings does not count and a repeated marker for the same rule and line fails the run, and the report lists hits, misses and false positives per rule, with high-impact rules in their own table, a per-checker summary of true positives, misses, false positives, recall and precision, and the size of the case set on the first line. Findings and expected cases are matched one to one, and a finding at least as close to a look-alike negative as to any positive counts as a false positive.
- CI runs the benchmark when the checkers, CLI, polyglot engine, dependencies or benchmark change. It fails on a miss or false positive that `bench/detection/known-failures.json` does not list, and when a rule's expect or clean cases differ from the inventory in that file, so dropping or swapping a manifest entry or a case cannot change the comparison set unnoticed. The report also names every rule below the 80% precision floor.
- Show short source replacements and review guidance at the end of flagged lines in editors with LSP inlay hints. Hover the hint for the full explanation and suggested change. In the Loadwise desktop extension, press Tab on the flagged line to apply its single eligible autofix.
- Run `npm run test:unit` for fast local feedback, or rerun the unit tests against an existing build with `node dist/scripts/run-tests.js --unit`. The full test suite still includes the unit tests and the CLI, Git, and editor integration tests.
- `frontend-render-blocking-script` reports a JSX `<script src>` inside `<head>`, `next/head` or the `next/document` `Head` that has no `async`, `defer` or `type="module"`, which blocks parsing and first paint on every page load. Scripts with a computed `async` or `defer`, such as `async={isProd}`, are left alone.
- `react-unthrottled-input-fetch` reports an `onChange` or `onInput` handler on a text field that calls `fetch()` itself, sending one request per keystroke.
- `angular-template-method-call` reports a component method or getter that loops over a collection and is bound in the component's template, so the loop reruns on every change detection pass. It ignores object-literal keys such as `{ active: isOn }` in a binding and marks findings contextual only under `ChangeDetectionStrategy.OnPush`.
- `vue-v-if-with-v-for` reports a `v-if` that reads the loop variable on the same element as `v-for` in a `.vue` template.
- `next-server-fetch-waterfall` also checks App Router layouts and Pages Router `getServerSideProps` and `getStaticProps`.
- `GOVERNANCE.md` describes how decisions are made, the maintainer roles and how releases continue if a maintainer is unavailable, and `ROADMAP.md` states the intended work and non-goals for the next 12 months.
- The docs gain an architecture overview (`docs/architecture.md`) and a security assurance case (`docs/security-assurance.md`) with Loadwise's own security requirements, threat model, design principles and supply-chain controls.
- `SECURITY.md` explains what happens after a vulnerability report: triage, the fix in a private advisory, publication with a CVE when warranted, and reporter credit.
- Security rule `github-actions-script-injection` flags workflow and composite action scripts that expand attacker-controlled event text such as an issue title or branch name, so a crafted title cannot run commands in CI. It matches fields in any letter case and in bracket form (`github.event.issue['title']`), `toJSON(github.event)`, and `${{ env.NAME }}` when a step, job or workflow `env:` sets `NAME` from event text. A field used only inside `contains`, `startsWith` or `endsWith`, or in a `==` or `!=` comparison, expands to true or false and is not reported. No fix: pass the value through `env:`.
- Security rule `github-actions-pull-request-target-checkout` flags `pull_request_target` and `workflow_run` workflows that check out the pull request's code (its head SHA, ref, fork repository, merge commit or `pull/<number>/head` ref), directly or through an `env:` variable, which would run it with the repository's secrets. A job or step `if:` that limits the checkout to same-repository pull requests or to runs not started by a pull request makes the finding contextual. No fix: a human decides.
- Security rule `github-actions-unpinned-action` flags third-party actions and reusable workflows on a tag or branch instead of a commit SHA, any action on a branch such as `@main`, and `docker://` images without a digest. GitHub-owned `actions/*` and `github/*` actions on a release tag are contextual and shown with `--include-contextual`. Full SHA pins, local `./` actions and digest-pinned images are not reported. No fix: a human picks the SHA.
- Security rule `dockerfile-npm-install` flags `RUN npm install` (shell form, exec form or a `RUN <<EOF` heredoc line) in a Dockerfile stage that has the lockfile, or builds `FROM` a stage that has it, so images install the locked versions with `npm ci`. The `package*.json` glob counts only when a `package-lock.json` sits beside the Dockerfile, and `--no-package-lock`, `--package-lock=false` and `--package-lock-only` installs are skipped. No fix: a human decides.
- The security scan now reads `.github/workflows/*.yml` and `action.yml` files, including ones with a duplicate key or another non-fatal YAML error. A new docs page, Infrastructure coverage, lists the Docker, deployment and CI/CD files Loadwise checks and the known gaps.
- The security scan now reads GitLab CI (`.gitlab-ci.yml`, `*.gitlab-ci.yml`), Azure Pipelines (`azure-pipelines.yml`, `.azure-pipelines/*.yml`), CircleCI (`.circleci/config.yml`) and Bitbucket Pipelines (`bitbucket-pipelines.yml`) files.
- Security rules `gitlab-ci-script-injection`, `circleci-script-injection` and `bitbucket-pipelines-script-injection` flag commit, merge request and branch variables (such as `$CI_COMMIT_MESSAGE`, `$CIRCLE_BRANCH` or `$BITBUCKET_BRANCH`) that a script hands to `eval`, `sh -c` or inline interpreter code such as `python -c`, which parse the text as commands, including text passed on through an `echo` or `printf` command substitution such as `eval "$(printf '%s' "$CI_COMMIT_MESSAGE")"`. A plain `echo "$VAR"`, a single-quoted or escaped reference, and a value passed as a later argument are not reported, because the shell reads them as data. No fix: a human decides.
- Security rule `azure-pipelines-script-injection` flags `$(Build.SourceVersionMessage)`, `$(Build.SourceVersionAuthor)`, `$(Build.SourceBranchName)` and other commit or branch macros in script steps and inline script task inputs, which Azure Pipelines pastes into the script text before it runs. `circleci-script-injection` also flags `<< pipeline.git.branch >>` and other branch and commit pipeline values in run commands. No fix: map the value to an environment variable.
- Security rules `gitlab-ci-unpinned-include` and `circleci-unpinned-orb` flag GitLab includes from another project without a `ref:` or on `main`, `master` or `HEAD`, remote includes without an `integrity:` hash, components on `~latest` or a branch, and CircleCI orbs on `@volatile` or a `dev:` version. No fix: a human picks the version.
- Security rules `gitlab-ci-unpinned-image`, `circleci-unpinned-image` and `bitbucket-pipelines-unpinned-image` flag CI job images without a tag or on `:latest`. No fix: a human picks the version.
- The security scan now reads Terraform `.tf` files. Rule `terraform-admin-port-open-to-world` flags AWS security groups, Google Cloud firewalls and Azure network security rules that accept any address on SSH, RDP or a database port (ranges included, 80 and 443 excluded). Rule `terraform-storage-bucket-public` flags public S3 canned ACLs, S3 public access blocks turned off, Cloud Storage grants to `allUsers` and anonymous Azure containers. Rule `terraform-database-publicly-accessible` flags `publicly_accessible = true` databases, Cloud SQL networks open to `0.0.0.0/0` and Azure database firewall rules covering every IPv4 address. Rule `terraform-storage-encryption-disabled` flags an explicit `encrypted`, `storage_encrypted` or `at_rest_encryption_enabled` set to `false`. Rule `terraform-hardcoded-credential` flags literal secrets in provider, resource and module credential arguments, including any argument ending in `_password` or `_secret`. Only literal values count: variables, references and interpolated strings are skipped. No fix: a human decides.
- The security scan now reads Jenkinsfiles (`Jenkinsfile`, `Jenkinsfile.*`, `*.jenkinsfile`). Rule `jenkinsfile-script-injection` flags `sh`, `bat` and `powershell` steps that interpolate a branch name, pull request field or build parameter with a Groovy double-quoted string, so a crafted branch name cannot run commands on the agent. Rule `jenkinsfile-credential-interpolation` flags the same interpolation of a secret bound by `withCredentials` or `credentials()` in its block. Single-quoted scripts, `booleanParam` and `choice` parameters, comparisons and the condition of a ternary are not reported, while each result of a ternary is checked. No fix: use a single-quoted script.
- Security rules for Nginx and Apache configuration (`nginx.conf`, `httpd.conf`, `apache2.conf`, `.htaccess` and `*.conf` under `nginx/`, `conf.d/` and `sites-*/`): `web-server-directory-listing` flags `autoindex on` and `Options Indexes`, `web-server-version-exposed` flags an explicit `server_tokens on` or a version-revealing `ServerTokens`, `web-server-legacy-tls` flags SSLv3, TLSv1 and TLSv1.1 in `ssl_protocols` or `SSLProtocol` (including Apache `all` without `-TLSv1 -TLSv1.1`), and `nginx-proxy-pass-request-host` flags a `proxy_pass` upstream host taken from `$host`, a request header, a query argument, a cookie or a regex `location` capture. No fix: a human decides.
- Security rule `config-cors-credentials-any-origin` flags Nginx, Apache, `vercel.json`, `netlify.toml` and `_headers` blocks that allow credentials with `Access-Control-Allow-Origin: *` or a reflected `$http_origin`. A reflected origin counts as validated only inside an `if` that compares it with `=` or an anchored regex, behind a variable set only for listed origins, or after an `if` that returns for every other origin. A `map` from `$http_origin` protects only the headers that use its output, and not when its default or an unanchored entry copies `$http_origin`. Security rule `config-unsafe-security-header` flags headers explicitly set to a value that removes their protection: `X-Frame-Options: ALLOWALL`, `ALLOW-FROM` without `frame-ancestors`, and `'unsafe-eval'` in a script CSP. Missing headers are not reported. No fix: a human decides.
- Security rule `hosting-redirect-external-wildcard` flags `vercel.json`, `netlify.toml` and `_redirects` redirects whose destination host comes from a request parameter (`https://:splat`), an open redirect. No fix: a human decides.
- Security rules for `package.json` scripts: `package-script-remote-code` flags install lifecycle scripts, and the scripts they start, that download code and run it (`curl ... | sh`, also through `|&` or `tee`, and `node -e "$(curl ...)"`), and `package-script-tls-verification-disabled` flags scripts that turn off TLS verification (`NODE_TLS_REJECT_UNAUTHORIZED=0`, `strict-ssl false`, `--insecure`, `curl -k`). Commands that only `echo` or `printf` text are not read unless their output is piped or redirected. No fix: a human decides.
- Maintainability rule `then-chain-in-async` flags an async function that awaits or returns a `.then()` chain with a second `.then()`, an async handler or a multi-statement handler, so the code uses `await` with `try`/`catch` in one style. One-step chains such as `await fetch(url).then((res) => res.json())`, success and failure settled into a stored value, and chains in tests are contextual findings, and a chain on a dynamic `import()` is left alone. No fix: the rewrite moves code between callbacks.
- Maintainability rule `redundant-promise-wrapper` flags a `new Promise` that only forwards another promise to `resolve` and `reject`, so the inner promise is returned directly, including a member-call source such as `api.get(url).then(resolve, reject)`. No fix.
- Maintainability rule `node-callback-api` flags inline callbacks passed to Node.js `fs`, `dns`, `crypto` and `zlib` APIs that have a promise form, resolved through the file's imports and requires, so code moves to `node:fs/promises`, `node:dns/promises` or `util.promisify`. A callback that hands its error to the enclosing function's own callback, such as an http agent `lookup` hook, is left alone. No fix: callers change too.
- Maintainability rule `var-declaration` flags `var` in ES modules and TypeScript functions, so names are block-scoped with `let` or `const`. Ambient declarations, global-script `var`, hoisted top-level test mocks, ESLint `no-var` suppressions, minified lines, build output and bundled libraries are left alone. No fix.
- Maintainability rule `arguments-object` flags reads of `arguments` in modern files, so functions declare a rest parameter instead. Functions with named parameters (`arguments.length` arity checks, `super(...arguments)`), `dataLayer.push(arguments)`, `prefer-rest-params` suppressions and minified lines are left alone. No fix.
- Performance rule `next-sitewide-noindex` flags a Next.js root layout, `_app` or `_document` that marks every route noindex with no condition, so a staging robots setting cannot silently deindex production. Contextual. No fix: a human decides. It compares whole robots directives, so `max-image-preview:none` is not read as `none`.
- Performance rule `next-missing-route-metadata` flags an App Router page when neither it nor any layout above it sets a metadata title or description, so routes are not served without a `<title>`. No fix: a human decides. It skips redirect-only pages, pages marked noindex and signed-in or transactional routes, and tells a `'use client'` page to set metadata in a layout.
- Performance rule `next-client-fetched-page-content` flags a public Next.js page that fetches the content it renders inside `useEffect`, so the server HTML that crawlers read is not empty. Contextual. No fix: a human decides. It counts only state set from a GET fetch's response (its `.then` chain or after its `await`), not error messages or credential state such as an HMAC session.
- Performance rule `frontend-navigation-without-link` flags an `onClick` that only navigates to an internal path, so links stay crawlable and open in a new tab. No fix: a human decides. It skips `/api/` targets and reports signed-in targets such as `/account`, and navigation inside a dashboard or admin package, only with `--include-contextual`.
- Maintainability rule `tsconfig-strict-disabled` now also reports a config that turns strict mode on but sets `strictFunctionTypes`, `strictBindCallApply`, `noImplicitThis`, `useUnknownInCatchVariables` or `strictBuiltinIteratorReturn` back to `false`, in the config or in a relative base it extends. It follows relative `extends` chains up to the repository root and counts TypeScript 6.0's strict default.
- `tsconfig-strict-disabled` now reports a config that never sets `strict` when the project's installed or declared TypeScript is older than 6.0, where `strict` defaults to off. It stays quiet when the version is unknown, when a package `extends` might set `strict`, and for solution configs and shared bases. A plain `tsconfig.json` without `include` or `files` counts as compiling its folder, and a base that only test configs extend is still reported. A config that another config extends but that selects its own files with `include` or `files` is reported once, and the configs extending it are not. A workspace package scanned alone takes the TypeScript version from the repository root.
- `tsconfig-strict-disabled` messages now name only the checks a config leaves off, so a `"strict": false` config that keeps `strictNullChecks` on no longer reads as allowing null values. The rule page explains what each strict flag catches.
- Report candidate unused installed runtime dependencies in complete scans of private projects without package workspaces. The rule uses source and configuration references and leaves removal to review.

### Changed

- The test runner's `--ci-shard` option accepts several shard numbers, such as `--ci-shard=1,3/4`, to run them in one Node process. The slow-suite weights are refreshed from hosted CI timings, so the CI shards finish closer together.
- The package smoke test and the representative recall cases moved from the first Node 24 test shard to the Node 22.13.0 smoke-test job, so that shard no longer gates pull request feedback on them. Each still runs once per run.
- The two native-engine test shards (and the macOS native halves) are split by suite weight through `run-tests --ci-shard=N/2`, covering the same files as before. Weighted suites are now balanced over the suites a run selects, so an explicit file list is balanced too.
- A failed read of the pull request labels (a rate limit, say) no longer fails the `scope` job; it runs the full matrix as if the `full-ci` label were set and logs a notice.
- The AI review rotation reviews each pushed head commit of a ready pull request once, including pushes after an earlier review, instead of only the first. A newer push cancels the rotation for the older commit, a re-run for an older commit stops before it can cancel the current one, and a duplicate event for a commit already handled posts nothing. A Qodo review counts only for the commit its comment links.
- When every reviewer hit its quota or posted nothing in time, the commit is marked deferred in the PR comment and the job summary, with each reviewer and why, and the job still passes.
- The AI review rotation polls every 60 seconds instead of 30, to stay inside the workflow token's hourly API limit (estimate) when several pull requests wait at once.
- The AI review rotation waits about 75 seconds before asking the first reviewer and stops quietly if a newer push arrived, so two quick pushes use one reviewer request.
- Reviewers that failed or timed out on a pull request's previous commit are asked last for its next commit.
- A rotation for the same commit that began longer ago than the 90-minute budget (a pull request made ready again much later) starts again instead of ending as deferred, and still counts a review completed since the old start.
- Show the reason, recommended action, and a bounded code preview in editor hovers. The Problems list shows a short finding summary, and Quick Fix still applies the original edit.
- Send full end-of-line recommendations to LSP clients so editors with soft wrap can display long guidance without a hover.
- `loadwise fix --help` opens with examples and groups its options into edit mode, scope, and output and safety. Every option is still accepted.
- SECURITY.md now supports only the latest minor line, and keeps the previous line listed until the new line is live on npm; 0.8.x and 0.7.x no longer receive security fixes. GOVERNANCE.md records that the lead maintainer grants the co-maintainer GitHub admin and npm publish access when needed.

### Fixed

- Accessibility rule `a11y-button-missing-name` now reports an unnamed icon button rendered by a JSX branch (`open && <button>`) or a list callback (`items.map(...)` or `flatMap`), which render as written; buttons passed as props, render slots, function children or callbacks to other helpers stay unreported because the receiving component may name them.
- `a11y-button-missing-name` now reports a button whose only content is an empty icon-font element or a decorative `<img alt="">`, such as `<i class="fa fa-trash">` or an empty `<span class="icon">`. A span class counts as an icon class only when it is a Font Awesome (`fa`, `fas`, `far`, `fab`, `fal`, `fad`, `fat`, `fa-*`), Bootstrap Icons (`bi`, `bi-*`), Material Design Icons (`mdi`, `mdi-*`) or Glyphicons token, or contains `icon` as a whole segment, so `lexicon` or `fare` does not.
- `a11y-missing-form-label` and `a11y-button-missing-name` no longer accept a blank `aria-label`, `title` or `aria-labelledby` as a name, nor an `aria-labelledby` whose IDs a complete HTML document does not contain.
- `unbounded-list-query` follows a query result's local only through the binding it declares. A same-named local in a nested block or callback, an outer variable the query's branch shadows, or an object key such as `{ rows: rows.length }` no longer makes the query look like a list response.
- `unused-import` treats a `var` declared anywhere in a function body, including in a nested block or loop head, as hiding the import from that whole body. A `var` in a nested function, a block-scoped `let`, and parameter defaults still read the import.
- Fixing an `unused-import` finding removes the other names of the same import only when the scan also reported them, so a name that the configured `jsxFactory` reads is kept.
- `pg-query-in-loop` reports a query inside a `map`, `forEach` or `flatMap` callback over untyped rows, such as `result.rows.map(...)` in JavaScript without `@types/pg`, as a contextual finding, as `prisma-query-in-loop` already did.
- `unbounded-list-query` follows destructured results such as `const { rows } = await pool.query(...)` to the response, as it already did for `result.rows`.
- `array-repeated-membership` also reports `indexOf()` used only as a membership test (`!== -1`, `>= 0`, `< 0` and similar) on a reused array inside a loop.
- `json-stringify-in-loop` treats a value passed to a bare `write(...)` or `push(...)` sink, such as a writer callback, as per-item output and no longer reports it. It still reports serialization passed to a bare `write()` or `push()` project helper that does not hand its argument on to a stream, array, file or console call, such as one that only collects or compares values. Injected writers and helpers that write the line out stay exempt.
- Reliability rule `floating-promise` now reports a promise dropped inside a plain `forEach` callback of an async function or request handler, such as `emails.forEach((email) => { sendWelcomeEmail(email); })`.
- Reliability rule `react-state-mutated-in-place` now follows an element looked up with `find`, `findLast`, `at` or an index (`const row = rows.find(...); row.count += 1; setRows(rows)`) and an in-place `sort`, `reverse`, `fill` or `copyWithin` handed straight to the setter (`setTags(tags.sort())`). It no longer treats an element read through a possible getter, by unresolved index or by `.at()` and `.find()`, as part of the state, nor the state binding as unchanged after it is assigned one of its own elements.
- Maintainability rule `dependency-cycle` now treats imports read in a top-level `try` or `finally` block, or in the body of a plain immediately invoked function such as `export const config = (() => ...)()`, as read at load time, so the cycles they close are reported. Reads in a `catch` block, an async or generator function, or a function called later stay deferred.
- Maintainability rule `unused-export` counts only the destructured names of `const { a, b: c } = await import('./m')` as used, so the module's other exports are reported. A rest element, a computed key or a `default` key still uses the whole module. It also treats a destructured `await import()` as using the whole module when the target's exported `then` reads `this`, because awaiting binds `this` to the module namespace.
- Maintainability rule `unused-import` reports an import whose every other occurrence is a property or member name, or a read of a parameter, local, catch binding or loop variable with the same name. Uses in type positions still count, and so do decorators and computed member names, which run outside the parameter scope of the method they belong to (`@Guard() run(Guard: string)`, `[key](key: number)`, `build(@Inject(token) first, token)`).
- Maintainability rule `unused-local-variable` reports a local whose name otherwise appears only as a property or member name, such as `const total = 0;` beside `order.total`.
- `next-server-fetch-waterfall` follows `const body = await response.json()` between requests, `fetch(...).then(...)` and `(await fetch(...)).json()`, read-only `cache`, `next` and `headers` options, and template-literal URLs that read no value the page computed. It also finds App Router pages of a Next package nested in a monorepo, which it previously skipped. It also treats a `.then()` callback as dependent when it writes through a local alias of outer state or is a named function that writes outer state, and stops skipping a body read whose destructuring default has side effects.
- `react-index-as-key` reports keys built only from the map index, such as `` `row-${index}` ``, `'row-' + index`, `String(index)` and `index.toString()`.
- `react-inline-object-in-jsx-prop` also reports inline array literals and inline functions passed to a `memo()` component.
- `dom-layout-thrashing` reports layout reads mixed with DOM writes inside `forEach` callbacks over arrays and NodeLists, as it already did for loops. It also checks the statements of an async `forEach` callback before the first one that may `await` for layout reads mixed with DOM writes.
- `dom-listener-without-cleanup` accepts the shorthand `{ signal }` option and no longer reports those listeners.
- `vue-watch-missing-cleanup` reports an Options API `mounted` hook in `defineComponent` that starts a global listener, interval or socket with no `beforeUnmount` or `unmounted` hook. It reads the Options API hooks in effect: a later spread that replaces `mounted` or may supply a teardown hook keeps it quiet, a teardown hook passed by name is read through its declaration, and a teardown that only releases other kinds of resource no longer hides a leaked timer, listener, connection, observer or subscription.
- `reduce-copy-accumulator` is contextual when it reduces over a parameter and every resolved caller in the project passes an array literal of at most 16 items, such as `generateOptionsData(frame, ['include', 'fields'])`.
- Keep oversized edit-hook feedback in a private local report and include its path in the agent message. Terminal checks requested with `--review` save structured findings that the agent verifier can read.
- Distinguish a matching Firebase Web configuration and a matching environment-schema codemod snippet from ordinary credential values. Both remain available for contextual review.
- Detect high-entropy credentials in tracked environment templates such as `.env.example`, including passwords embedded in connection URLs. Reports redact the credential value.
- `dockerfile-npm-install` no longer reports `npm --package-lock=false install` or `npm --no-package-lock install`; the no-lockfile options count before the subcommand too. It now also reports installs after `if`, `while`, `until`, `then`, `do`, `else` or a `!` negation, after a quoted assignment such as `FOO="a b"`, inside `sh -c "npm install"` (also `bash`, `dash` and `ash`) or `["sh", "-c", "npm install"]`, with options that take a separate value (`--registry <url>`, `--omit dev`, `--tag next`), with redirections, and with `bash -lc` or `zsh -c`. Quoted or printed text such as `echo "cd app && npm install"` is no longer reported, and `else npm install` after a `[ -f package-lock.json ]` test is contextual.
- `github-actions-script-injection` now reports `eval "$TITLE"`, `eval "echo $TITLE"` or `sh -c "$TITLE"` when `TITLE` is set from event text through `env:`, also after assignments, in a `case` arm or `{ ...; }` group, and in a quoted one-line `run:` (not in comments, printed strings or as an escaped `\$TITLE`), `toJSON(github.event.workflow_run.head_commit)` and `toJSON(github.event.workflow_run.head_repository)`, and untrusted fields after a quoted `'}}'` in the same expression.
- `github-actions-pull-request-target-checkout` now reports a literal `pull/123/head` ref, and a trusted-code `if:` that is compared again (`(guard) == false`, `false == (guard)`) no longer makes the finding contextual. The GitHub Actions rules now follow YAML aliases on `on:`, `uses:`, `with:` and action inputs, and report them at the alias.
- Recognize provably published client environment values from static Next.js configuration while retaining warnings for sensitive or unverified values.
- The scan cache no longer replays a stale report when a scan reads sources from outside the repository.
- A checker that follows an import to a source file outside the Git repository, for example to `../shared/util.ts` from a repository scanned out of a parent folder, now runs afresh each time instead of storing its report.
- The same holds for JSON modules, manifests, configs and Prisma schemas read from outside the repository unless the cache key already holds them, for sources read asynchronously, and for reads through a link that leads out of the repository, `node_modules` included.
- A scan also misses when a `node_modules` install, `package.json`, `lerna.json` or `pnpm-workspace.yaml` in any folder above the repository changes, wherever it was launched from.
- A linked file in the repository is keyed by its target's contents, and a linked folder that points outside the repository turns the cache off for that scan.
- `--uncommitted` runs are no longer cached, so committing the scanned changes no longer replays the earlier report.
- On Windows with `core.autocrlf`, unchanged files checked out with CRLF line endings are identified by their Git blob instead of being read and hashed again.
- Changed-line maintainability scans leave rules turned off in the config out of `skippedRules`, `partialRules` and the skipped-rules note, and print no note when nothing enabled was skipped. `dependency-cycle` is no longer reported as partly checked when every source file changed.
- `rel contracts` no longer starts one `git show` per file missing at the base, or re-reads tRPC initializer files the batched base read already returned.
- Security rule `react-dangerously-set-inner-html` now reports a destructured prop of an arrow or function-expression component (`const View = ({ html }) => ...`), which was read as the component function and passed as safe, and recognizes React JSX that has no React import or resolved types when the project's `package.json` depends on `react` or `preact`.
- Security rule `prototype-pollution` accepts a `const` `Set` of blocked keys (`if (BLOCKED.has(key)) return;`) that lists `__proto__`, `constructor` and `prototype`, when the set is not exported and every reference is a `.has()` call or `.size` read; an alias, a computed `['delete']` call or passing the set to a function keeps the write reported. It also no longer reports `target[key] = target[key] ?? {}` in a recursive merge, which stores back the value it read; the merge call and the leaf write stay reported.
- The SQL text rules (`mysql-dynamic-query-text`, `knex-raw-dynamic-text`, `typeorm-dynamic-query-text`, `sequelize-dynamic-query-text`, `prisma-raw-unsafe-dynamic`, `drizzle-sql-raw-dynamic`, `pg-dynamic-query-text`) treat a lookup in a file-local `const` object of string literals (`SORT_COLUMNS[sort] ?? 'created_at'`) as fixed text when nothing writes to the object, counting `(TABLE[k]) = v`, `TABLE[k]! = v`, `[TABLE[k]] = [v]`, `for (TABLE[k] of xs)` and `delete` as writes, and an `export { TABLE }` or `{ TABLE }` as publishing it. `pg-dynamic-query-text` also accepts a parameter declared as a string-literal union (`table: 'orders' | 'users'`) unless it is decorated, as NestJS `@Query()` parameters are, or reassigned.
- Security rule `hardcoded-secret` reports a generated-looking password in a connection URL (`postgres://app:Tr0ub4dor-8cZx@db/app`); default passwords and placeholders, including template placeholders such as `{{db_password}}`, `$(DB_PASSWORD)`, `%DB_PASSWORD%` and `__DB_PASSWORD__`, stay quiet. This includes a template whose host is interpolated (`` `postgres://app:Tr0ub4dor-8cZx@${host}/app` ``). It also reports an unfilled secret phrase ending in `here` (`cookieSecret: "session_cookie_secret_key_here"`) in a runtime config file or `process.env` fallback, where every deployment would share it.
- Security rule `open-redirect` accepts a complete relative-path check written as a ternary, `res.redirect(ok ? next : '/')` or a `const` set to one, as it already did for an `if`, so the rule's documented example is no longer reported; the example now also rejects backslashes, tabs and line breaks. A conditional target is judged as a whole first, so a complete check or literal allowlist after `const target = next ? String(next) : '/'` quiets it, and consts that read each other no longer overflow the stack and skip the file. A complete check on the same request property (`req.query.next`), including the rule's own suggested fix, now quiets the redirect, unless `req` or `req.query` is passed to a call before it.
- Performance rule `service-query-in-loop` now suggests the batch that matches the loop: one batch read when the called methods only read, one bulk write when they only write, both when they do both, and "one batched query" when the method names do not say. It used to suggest a bulk write for read-only loops.
- Performance analysis no longer stops on a file whose method has a string-literal name with regular-expression metacharacters, such as `'a['`, when checking whether project callers rename it.

### Security

- Harden fix writes, glob matching and the shared `check` pass. A fix now checks that each staged file resolves inside the checked folder before the file receives any text. It also refuses to replace a target that no longer resolves to itself. Config ignores, workspace lists and tool-config globs now match in time linear in the path, with bounded cache memory, so a pattern of many `*` can no longer stall a scan. When one checker fails while reporting in the shared `check` child, the other checkers keep their results, and the failed checker is named and reported as incomplete. An unexpected error still reaches crash reporting.
- On Windows, the scan cache is used only when its folder resolves inside your user profile or `LOCALAPPDATA` with no junction or symbolic link on the path. Before, Windows skipped the owner and permission checks, so another local user who could write to a shared `LOADWISE_SCAN_CACHE_ROOT` could plant a cached report that hid findings. Any other cache root now runs uncached, with a note.

## [0.9.0] - 2026-12-05

### Corpus validation

- This release has a one-time exception to the full corpus and per-rule precision gates. The pre-release benchmark completed 81 of 85 repository and checker combinations. The published corpus scorecard uses the previous baseline.
- Juice Shop reliability and maintainability skipped 39 incomplete challenge snippets. Medusa maintainability skipped 22 API documentation examples with JavaScript syntax errors. Infisical maintainability skipped two Go 1.27 files that use generic methods and one generated Go file that exceeds the parser size limit.
- Labelled performance precision was 87.3% across the 17 completed performance runs. `reduce-copy-accumulator` reported 7 true positives and 4 false positives, giving 63.6% precision against an 80% floor. The benchmark also recorded one contextual miss for that rule.

### Added

- The standalone accessibility checker can preview removing autoplay from static HTML media with visible playback controls. The contextual preview is opt-in and bulk automatic fixes leave the media unchanged.
- The accessibility checker can report competing autofocus targets in complete static HTML documents when contextual findings are included.
- Report action links with unusable destinations and custom checkbox or switch widgets without an explicit checked state.
- The accessibility checker finds static markup in explicitly named Jinja HTML templates and preserves source positions through template comments, raw blocks, and dynamic branches.
- Flag native buttons with no accessible name and native buttons nested in links or containing links when markup shows the controls statically.
- Positive tabindex findings can preview changing a literal to zero on a natively tabbable control in static HTML. Applying the fix requires review of the resulting focus order.
- The accessibility checker scans intrinsic static markup in Astro components. Frontmatter, expression islands, and unknown components are outside this coverage.
- Report ambiguous or broken ID references in complete static HTML and exposed SVG images without accessible names. Attribute values that need HTML entity decoding stay outside the static proof.
- Review named static HTML tables with rectangular data cells and no visible header associations.
- Review whether static videos need captions when markup shows a media source and controls without a track.
- Offer a reviewed edit for one static `user-scalable=no` or `user-scalable=0` directive in a plain HTML viewport without another zoom limit.
- The GitHub Action accepts `base-sha`, `config`, `baseline`, `workspaces`, `skip`, `min-impact`, `ignore`, `include-contextual` and `online` inputs, and sets `exit-code` and `sarif-file` outputs.
- The GitHub Action caches its built runtime with `actions/cache`. With only an `on: pull_request` trigger, each pull request saves its own copy; also run the workflow on `push` to the default branch to share one cache across pull requests.
- `loadwise agent init` registers the after-edit hook and the `loadwise` MCP server for every supported AI coding tool from the locally installed package: Claude Code (`.claude/settings.json`, `.mcp.json`), GitHub Copilot (`.github/hooks/loadwise.json`, plus `.mcp.json`), Gemini CLI (`.gemini/settings.json`), Codex (`.codex/hooks.json`, `.codex/config.toml`), Cursor (`.cursor/hooks.json`, `.cursor/mcp.json`), Devin (`.devin/hooks.v1.json`, `.devin/mcp_config.json`) and Cline (`.cline/hooks/PostToolUse.sh`, `.clinerules/hooks/PostToolUse`, and its user-level MCP file). Every hook runs the same checks from a launcher that finds the installed script from any folder and does nothing before install, and returns the same feedback in that tool's documented format. Project MCP entries are portable (`node` plus a project-relative path). `--tools` adds a tool without its project folder, `--global` writes the Cline MCP file, and `--no-edit-hooks`, `--no-mcp`, `--edit-hooks off` and `--mcp off` skip or remove only Loadwise's entries.
- Ship a JSON Schema for agent verification outcome files.
- Compare statically resolvable tRPC procedure contracts and Protobuf field and service contracts across Git revisions.
- Scan pinned crates.io packages from Cargo.lock with ecosystem-aware advisory requests and caching. Explain which Cargo identities were skipped and when reachability is unknown.
- `loadwise check --watch` reruns the configured checker selection when project inputs change. JSON mode prints one combined snapshot per line.
- Opt in to local Claude edit-hook status messages with `LOADWISE_HOOK_DEBUG=1`.
- Report edited polyglot source, Dockerfiles, and SQL files in migration directories or beside a Drizzle journal in the Claude Code edit hook.
- Expose GitLab Code Quality, JUnit, and Checkstyle reports from the combined check command.
- Render combined check results as Markdown or standalone offline HTML, including coverage gaps.
- Allow ordered exceptions in configuration ignore globs to scan selected files or subtrees within excluded directories.
- Add contextual review guidance for explicitly configured security middleware and redirect predicates.
- Add a contextual reliability finding for synchronous Node text edits that can change invalid UTF-8 bytes outside the intended edit.
- Generate sorted rule metadata, a canonical rule page, and positive and control test stubs for new maintainability rules.
- Offer a review edit for the literal newline delimiter on a proven CRLF-sensitive split. The edit is not offered when the split lines are joined again in the same file, where it would turn CRLF line endings into LF.
- Review synchronous waits on known C# Task parameters inside async methods. Reading `.Result` after an earlier `await Task.WhenAll(...)` that lists the task in the same block is not reported.
- Read npm identities from current Deno and Bun text lockfiles for opt-in advisory lookups. Report unsupported identities and distinguish unknown production reachability.
- Report removed Node crypto helpers, recursive rmdir options and explicit use of deprecated built-in punycode or domain modules.
- Warn about discarded byte counts in loops using low-level Node file writes.
- Flag standalone calls that discard the result of Node.js synchronous signature verification.
- Report returned Drizzle relational lists without limits and repeated execution of raw Drizzle SELECT queries.
- Make the minimum syntax-tree size configurable for duplicate JavaScript and TypeScript implementations.
- Report repeated AWS SDK v3 DynamoDB point reads and explain partial batch retry considerations.
- Add an editor setting that uses each workspace folder’s configured checker list.
- Expose workspace rescans and dismissal management in the VS Code command palette.
- Add an offline editor doctor command for checking project setup and installed editor support.
- Report Entity Framework Core DbSet queries that materialize rows only to count them.
- Report Entity Framework Core queries executed for each item in a foreach loop.
- Report request-derived Elasticsearch size and from parameters with no local upper cap.
- Offer a review-only Error cause edit for simple catch and rethrow findings.
- List and filter rule IDs using loadwise explain --list.
- Accept comments in Loadwise configuration files explicitly selected with a `.jsonc` extension.
- Offer individually reviewed edits for project-configured PostgreSQL connection acquisition timeouts and OpenAI output-token budgets when the installed types support the setting.
- `loadwise fix --patch` exports a read-only Git patch with the same file changes as applying the selected fixes with `--no-format`.
- An applied fix can opt in to exact reversal evidence. Preview the recorded inverse with `loadwise fix --reverse <run-id>` and confirm it with `--apply`. A changed or missing target blocks the complete reversal.
- Offer a targeted edit for direct .only calls on proven Node and Vitest test registrations.
- Report Go database/sql Rows iterators that return early without closing or return success after exhaustion without checking Rows.Err.
- Report malformed static document language tags while accepting well-formed, private-use and grandfathered tags.
  Offer a reviewed edit when a standalone HTML document can copy its explicit XML language into a missing HTML lang attribute.
- Security rule `insecure-deserialization` (CWE-502) flags request data passed to deserializers that rebuild and run functions from their input: node-serialize `unserialize`, serialize-to-js `deserialize` and funcster `deepDeserialize`. node-serialize calls were reported as `code-injection` before and now report only under this rule. No fix: parse the input as data instead.
- Preview and approve individual findings across checkers with `loadwise fix --interactive`.
- Accept native Jaeger and Zipkin JSON exports in the repeated database trace evidence command.
- Report unsynchronized use of shared Java SimpleDateFormat fields.
- Report contextual advice when a stateless, fixed RegExp is allocated for one immediate match in a loop.
- Accept comments in policy files named with a `.jsonc` extension, both the query policy passed with `--policy` and the maintainability policy passed with `maint --config`, matching `loadwise.config.jsonc`. Syntax errors in those files report the line and column.
- Review direct Kotlin coroutine runBlocking calls inside suspend functions with `loadwise rel polyglot` and in the editor.
- Security checks can verify a configured tenant predicate on a typed Kysely read. Dynamic or composed reads produce contextual findings when the scanner cannot prove their scope.
- Document running Loadwise alongside a linter and assigning overlapping JSX accessibility checks.
- Load validated project JSON rule packs for declarative static import checks with stable IDs across CLI reports, baselines, and editor diagnostics.
- Report direct reads of locally owned Go HTTP response bodies and Python file handles that return their contents without closing the resource.
- Set LOADWISE_MAINT_WORKERS to bound the number of maintainability analysis workers on memory-constrained runners, including a single-threaded scan.
- Support staged, uncommitted, Git ref and workspace filters in the read-only MCP check tool.
- Report the blocking index built by an inline UNIQUE constraint when adding a column to an existing PostgreSQL table.
- Report unbounded MikroORM collection reads returned from request handlers when the receiver and overload are known.
- `perf db` takes `DB_ALLOW_PUBLIC_KEY_RETRIEVAL=1` to pass `allowPublicKeyRetrieval: true` to mysql2, so MySQL users without TLS who connect with `DB_HOST`-style variables can log in on mysql2 3.26.0 and later. It is off by default, and a `PUBLIC_KEY_RETRIEVAL_NOT_ALLOWED` failure now explains the choices: TLS (preferred), the variable, or `?allowPublicKeyRetrieval=true` on the URL, and that opting in exposes the password to a man-in-the-middle.
- Report MySQL filesort and temporary-table work when the query plan estimates a large input.
- Add the reliability rule `numeric-array-default-sort`, which reports lexicographic default sorting on arrays of numbers.
- Report repeated front removal in unbounded array FIFO drains.
- Report contextual advice when a known Next.js Server Component page awaits two independent literal GETs in sequence.
- Expose a typed, read-only `scan()` from the `loadwise` Node.js package with the CLI's findings and coverage notes.
- Flag HTTPS agent callbacks that discard Node's built-in hostname verification result.
- Show resolved npm dependency paths for known transitive advisory occurrences, with exact versions and declaring workspace paths.
- Trace request data from Oak Router handlers and verified Oak context types.
- Report incompatible changes to OpenAPI 3.1 schema type sets and removal of named webhook operations.
- Add standalone PHP and Ruby performance checks for repeated Eloquent and Active Record key lookups.
- Document the Loadwise finding that led to independent verification of a Playwright launch-server startup exit-status bug.
- Apply the configured long-parameter-list limit to supported function signatures in Python, Go, Java, C#, and Rust.
- An opt-in, read-only pilot can preview the exact standalone Python debugger statement replacement for a saved maintainability finding after verifying the source hash, scan scope and parser output.
- Opt in to advisory Python requests timeout and Go HTTP handler deadline findings with `loadwise rel polyglot --include-contextual`.
- Illustrate representative Go, Python and C# diagnostics in rule explanations and editor hovers.
- Report PostgreSQL migrations that request ACCESS EXCLUSIVE locks on existing tables.
- Detect current PostHog private key and PyPI token shapes in source literals and tracked files with matching placeholder handling.
- Provide a pre-commit framework hook that runs the project's installed Loadwise on staged lines.
- Set `LOADWISE_ALLOW_BIOME=1` to allow a package's configured local Biome formatter to format applied JavaScript and TypeScript fixes. Loadwise records formatting against each fix's own rows and keeps the unformatted fix when Biome would change unrelated lines or introduce a syntax error.
- Report promise-returning predicates passed to native synchronous array methods. Without `strictNullChecks`, only async function predicates are reported, so a presence check on an optional promise field stays quiet.
- Report async executors passed to the built-in Promise constructor.
- Python maintainability checks report production debugger calls and exclude the script-only body of a main guard.
- Report direct mutations of shared list, dictionary, or set defaults in Python functions. Parameters named as deliberate caches, such as `memo` or `_cache`, are not reported.
- Review Python sqlite3 queries in function bodies that compose values in simple SELECT, UPDATE, INSERT and DELETE statements with f-strings instead of binding them.
- Releases from 0.9.0 carry `loadwise-<version>.intoto.jsonl` next to the Sigstore bundle: the bundle's signed SLSA build provenance for the editor packages as DSSE envelopes, one per line, in the layout SLSA tooling and OpenSSF Scorecard read.
- Preview an email autocomplete token for an explicitly labeled personal email field in static HTML or JSX. The review asks whether the field collects the user’s own address.
- Rust reliability checks report direct blocking standard-library calls in async functions and explicitly typed standard mutex guards held over an adjacent await.
- Detect directly connected Node file streams that truncate their own source.
- Preserve ordered traces, related locations, known source ranges and registered rule metadata in SARIF. Export verified, nonconflicting single-line replacement suggestions with artifact hashes.
- Include reviewed CWE tags in SARIF for security rules covering path traversal, command injection, cross-site scripting, SQL and LDAP injection, open redirects, server-side request forgery, and XML external entities.
- Provide opt-in scan cache diagnostics and configurable retention for isolated cache roots.
- Report independent Elasticsearch and OpenSearch get or search operations issued for each loop item.
- `loadwise sec --json` reports the `engine` that scanned the sources (`js` or `native`), as `loadwise perf --json` and `loadwise rel --json` already do.
- Review request data that selects the executable at a recognized process-launch call.
- Review untrusted Content-Disposition filenames and Stripe webhook handlers that persist a body before verification.
- Review raw HTML bindings in Vue and Svelte templates.
- Review resolved js-yaml schemas that enable unsafe constructors.
- Review DES selection in Java and distinguish adjacent encryption and decryption modes.
- Review explicitly privileged containers in Kubernetes workloads.
- Review use of legacy deserializers with explicitly identified request streams.
- Allow an explicit four-hop caller trace for the security checker while retaining the three-hop default.
- Allow workspace policies to inherit a shared local Loadwise config, with cache invalidation and editor refresh when inherited policies change.
- Generate opt-in Bash and PowerShell 7 completion scripts from the supported Loadwise command help.
- A manually run **sign published release** workflow attaches a Sigstore bundle to a release published before signing existed, after checking each file against the digest GitHub or npm recorded. `docs/release-signatures.md` shows how to verify it.
- The migration checker recognizes SQLite projects and flags destructive drops and renames. It accounts for transactional table rebuilds and rollbacks, reports the column-list rebuilds that Prisma and drizzle-kit generate as contextual, reads index, view, trigger, pragma and `VACUUM` statements as safe, and reports other unsupported statements for review. The Postgres and MySQL fixes are not offered for SQLite findings.
- Inspect SELECT query plans for local SQLite databases in read-only mode. A file that is not a readable SQLite database is reported as a usage error.
- Flag supported offline SQL Server rowstore index builds on existing tables. A `ROLLBACK` in a `CATCH` block after the `TRY` block committed keeps the tables created earlier in the migration known as new.
- Accept standalone polyglot rule IDs in project rule settings and per-file overrides.
- Preview and optionally save a starter rule configuration from the agent setup command.
- Allow selected console methods in production with the `stray-console` rule option `allowedMethods`, globally or in file overrides.
- Report per-item Supabase reads and returned collections without an explicit requested page size.
- Recognize Superstruct create and mask output for proven numeric and finite literal enum constraints while retaining provenance for open values.
- Vue and inline Angular list tracking findings offer review edits when an existing row ID identifies a candidate key. External Angular templates stay manual because multiple components may share them.
- Offer an individual review edit to wrap a thrown string literal in an unshadowed built-in Error.
- Security rule `trust-boundary-violation` (CWE-501) flags request data stored without validation in application-wide state: Express `app.locals` (also through `req.app` or `res.app`, by assignment or `Object.assign`) and Koa `ctx.app.context`. Sessions and `res.locals` stay quiet. No fix: a human decides.
- Maintainability rule `explicit-any` flags an explicit `any` in TypeScript source, once per signature, member, variable or cast. Exported signatures, types and public class members are reported by default; local uses, generic instantiations and lint-disabled lines are contextual, and `extends` constraints and overload implementations are skipped. No fix: narrowing an `unknown` needs a human.
- Maintainability rule `unsafe-wide-type` flags the `Function`, `Object` and `{}` types, which accept almost any value, with the same default and contextual split. Idiomatic `string & {}`, `T | {}`, `T extends {}` and `Component<{}>` stay quiet.
- Reliability rule `unchecked-json-cast` flags `JSON.parse(text) as T`, `(await response.json()) as T` and `req.body as T` when the same function validates nothing with a schema or type guard. Request bodies are reported by default; parsed text and fetch responses are contextual.
- Preview a typechecked change for an explicitly disabled TypeScript strict setting.
- Security rule `weak-hash` (CWE-328) flags a request credential (session token, `Authorization` header, API key) hashed with MD5 or SHA-1 through `crypto.createHash`, a stream piped into it, or `crypto.subtle.digest('SHA-1', ...)`. Checksums and cache keys of other data, passwords (left to `weak-password-hash`) and HMACs stay quiet. No fix: a human decides.
- Security rule `xpath-injection` (CWE-643) flags request data concatenated into the expression text of the `xpath` package (`select`, `select1`, `evaluate`, `parse`), such as `xpath.select("//user[name='" + req.query.name + "']", doc)` over an `@xmldom/xmldom` document. Values passed as XPath variables stay quiet. No fix: a human decides.

### Changed

- The GitHub Action caches its built runtime with `actions/cache`, keyed by the Action's files and lock file, runner OS and architecture, and Node version. A later job reuses it only after verifying every file against the build's manifest and otherwise installs from scratch. Pull requests from forks never save the cache, and the cache staging directory is removed after each run.
- Measure GitHub Action setup and scanning separately and remove the staged runtime after each run while keeping SARIF available for upload. SARIF upload and exit-code propagation now run only after a successful scan step, and not when the workflow is cancelled.
- `committed-secret` findings now say the credential "is stored in a project file" instead of "is committed in a tracked file", because `--changed-since` also scans untracked files.
- Run `score-corpus` as a single combined `loadwise check` per repository by default (keeping `--per-pillar` for isolated pillar timings and adding `--save-reports <dir>`), and run light corpus repositories concurrently while serializing the four largest monorepos (`n8n`, `cal.com`, `strapi`, `medusa`).
- The pinned n8n credentialed-CORS finding is now labelled as a true positive, because the middleware is also registered when the environment mode is unset or blank.
- Index declarations and aliases once per file for CRLF-sensitive line comparison checks.
- The docs site lists the release signature guide and `SECURITY.md` links to it. The agent and Zed editor pages name every detected agent and the Zed extension install.
- Document configurable rule thresholds, their units, and their effective defaults on the corresponding rule pages.
- The `double-type-assertion` rule reports `as unknown as T` again when `T` is a bare type parameter with an `extends` constraint, because a plain `as T` is already checked against that constraint. Unconstrained type parameters, composite targets such as `Partial<Row>` and values whose own type is another type parameter stay skipped.
- The `double-type-assertion` rule no longer flags `as unknown as T` when the target type uses a type parameter declared by an enclosing function, method or class, because TypeScript cannot relate a value to such a type.
- Editor security diagnostics for TypeScript and JavaScript sources come from the incremental watcher, which already keeps the project's program for performance, reliability and accessibility, instead of a full `loadwise sec` type-check after every save. The separate security run now checks only secrets, Dockerfiles, workflows and other project files. Findings match a full `loadwise sec` run, and an edit to one file refreshes taint findings in the files it reaches.
- Docs, editor setup help and `agent init` output now call Cursor "Grok Build (formerly Cursor)" and Windsurf "Devin (formerly Windsurf)"; the `cursor`, `windsurf` and `devin` selectors are unchanged.
- Keep complete standalone polyglot reports during editor rescans triggered only by edits to existing JavaScript or TypeScript files.
- Wait to start the VS Code language server until a trusted local workspace has a supported input or a user runs a Loadwise workspace command.
- Reuse the original TypeScript program when isolating conflicting automatic fixes against the same file contents.
- Client barrel import findings offer review edits for multiple named imports when the installed package resolves each compatible subpath.
- Include Ruby, PHP, Kotlin, C and C++ in generated editor client setups.
- **Breaking:** Reject unused numeric options for GraphQL depth and batching rules. Configure limits in the server and keep the rule levels in Loadwise. Remove `maxDepth` and `maxBatchSize` from global rules and file overrides before upgrading, since unsupported options stop configuration validation before scanning.
- Internal maintenance with no effect on how Loadwise runs: quieter automated code review, CI and release workflow hardening (npm retries, editor packaging filters, approval-gated npm staging with resumable finalization), new contributor benchmarks and fuzz tests, corpus notes, generated changelog comparison links, Dependabot and repository config cleanup, and a contributing guide that explains the CI layout.
- Show sender validation as advisory for diagnostic-only or provably bounded iframe layout message handlers.
- Reuse invariant, non-stateful migration matcher expressions across clauses.
- Dispatch native frontend and backend rule candidates in compiler order without traversing the entire JavaScript-facing syntax tree twice.
- Document the JavaScript compiler fallback for npm registries that omit optional native binaries.
- `--staged`, `--changed-since` and `--uncommitted` read git through one parser for every checker. Performance, security and the `check` scope now match source extensions case-insensitively, so an edited `Upper.TS` is checked, and they no longer scan a file whose only change was deleted lines, since no remaining line can hold a changed finding.
- Changed-line filters ignore git `textconv` filters for maintainability too, so changed line numbers always refer to the file itself.
- Maintainability reports a git failure the way the other checkers do (`--staged could not read git changes: ...`, `git must be on PATH.`), stops a git read after 60 seconds in every checker, and rejects an empty `--changed-since` ref before calling git.
- Retry transient OSV responses within a shared retry budget while preserving initial request timeouts and support environment-configured trusted HTTPS mirrors with isolated, configurable cache freshness.
- The performance checker no longer reports `orm-query-in-loop` for a loop over chunks whose TypeORM filter is an array of `where` objects that each use `In(chunk)`, including one held in a `const`. It no longer reports `json-stringify-in-loop` for a per-row value bound in the parameters array of a `query` or `execute` call.
- The `pool-without-connection-timeout` message now asks for a timeout that fits the caller's connection acquisition budget instead of suggesting a few seconds, so snapshots or scripts that compare finding messages can change.
- Without a generated Prisma client, performance checks now recognise a `PrismaClient` built from `import { PrismaClient } from '@prisma/client'` (`new PrismaClient()`, a type annotation, or a project module that re-exports the client), so the Prisma rules still run on a fresh clone, at reduced precision. When a `schema.prisma` exists, the delegate must match one of its models. A same-named object that no `@prisma/client` import builds is not treated as a client, and projects with a generated client get the same report as before.
- Classify loop-copy findings as contextual when a fresh short array and a fixed literal loop bound prove the copied work is small.
- Block release tags unless the tagged commit is on `main` with green `check`, `codeql` and `scorecard` runs, and run the macOS test job on four shards so it no longer times out.
- Collect language, rule, and proposed edit details in the rule request form.
- SARIF output now tags every security rule with its CWE ids (`external/cwe/cwe-NNN`), not only the injection, cross-site scripting, open redirect, request forgery and XML entity rules, so code scanning dashboards and benchmarks can group all security findings by weakness. A rule that reports two distinct weaknesses, such as `cookie-missing-security-flags` (CWE-1004 and CWE-614), carries both tags.
- Reuse shared TypeScript configuration reads within each scan cache lookup and distinguish tracked from untracked inputs.
- Identify unmodified tracked text files by their Git blob id when validating the scan cache, so replaying an unchanged scan no longer rereads them. Modified, untracked, config and flagged entries are still read.
- Changed-line scans preload only files in scope and still read their dependencies on demand, reducing startup I/O for small changes in large projects.
- Build and package the security rule example tables as ES modules alongside their CLI and editor consumers.
- Add syntactic fast paths in `client-env`, `prototype-pollution`, `url-secrets`, and `sanitizers`, and memoize `declarationOf` in `bindings` to reduce TypeScript TypeChecker calls during security scans.
- **Breaking:** Honor the configured minimum cost when reviewing bcrypt password hashing. If a configuration sets `minCost` above 31, change it to a supported value before upgrading.
- `cookie-missing-security-flags` also checks hand-built `Set-Cookie` headers (`res.setHeader`, `res.set`, `res.header`, `res.append`, `ctx.set`, `res.writeHead`) whose cookie name and attributes are literal text, and `cookie.stringifySetCookie({ name, value, ... })`, with the same rules as `res.cookie`: a missing `HttpOnly` is reported by default, a missing `Secure` or `SameSite` is contextual.
- Security taint tracking follows request data through three more local shapes: elements appended to a local array with `push` or `unshift` before it is read (including values taken with `shift` or `pop`), getters on object literals and classes plus fields a class constructor assigns when the instance is created in the same function (`new Box(input).value`), and a nested function that returns a value captured from the call that created it (`const read = capture(input); read()`). A sanitized or constant value in the same shape stays clean.
- Without `node_modules`, performance checks now recognise `pg`, `ioredis`, `redis`, `knex` and `kysely` clients from their construction in the source (`new Pool()`, `new Redis()`, `createClient()`, `knex(config)`, `new Kysely()`) or a type annotation imported from the driver, so `pg-query-in-loop`, `redis-command-in-loop` and `orm-query-in-loop` still run on a fresh clone, at reduced precision. A same-named local object that no driver import builds is not treated as a client. Installed projects get the same report as before.
- `unguarded-boundary-access` still trusts a project parsing its own `package.json`, and now checks the fields it reads when the path is relative to the source file (`import.meta.url`, `__dirname` or `__filename`) and read with Node's `fs`: a field missing from that file on disk, or read after the parsed object was changed or passed elsewhere, is reported where earlier versions stayed silent. Other `package.json` reads, such as `readFileSync('package.json')`, stay exempt, and the result does not depend on Git. `JSON.parse` of text that only mentions `package.json` without reading it is now reported.
- A `--workspace` path that leaves the project, such as `../other` or a link to a folder outside it, now fails with "Workspace packages must stay within the configured project." instead of "matches no workspace package".
- Runs with `--workspace` skip the scan cache, so repeating the same workspace-scoped check scans again.
- `loadwise editor setup --editor zed` now installs a prebuilt Zed extension from the npm package, so Zed no longer needs Rust or a development extension. The extension chooses the server at launch from `lsp.loadwise.binary` settings, the project's `node_modules/loadwise`, the server recorded by setup or `loadwise` on `PATH`, so upgrading Loadwise never rebuilds it. Setup also turns off Zed registry auto-updates for this extension.

### Removed

- The Claude Code plugin and its `loadwise@loadwise` marketplace entry, and the Claude Code `/loadwise` command. Run `npx loadwise agent init` to install the same edit hook in the project; `--edit-hooks off` removes a `/loadwise` command that an earlier version wrote. If you installed the plugin, run `/plugin uninstall loadwise` in Claude Code first; until then `agent init` skips the Claude Code hook so edits are not checked twice.

### Fixed

- Update the VS Code extension's bundled `minimatch` dependency to 11.0.10 to address [CVE-2026-141514](https://github.com/advisories/GHSA-3924-r96c-gp9w).
- `a11y-button-missing-name` no longer reports a `<button />` template passed to a Base UI style `render` prop, written as `render={<button />}`, as `{ render: <button /> }` in story args, or returned by a local function called as `render={owner()}`. The component fills the button with its own children and label.
- Form-label and heading-order checks now follow children through same-file JSX wrappers that pass them unchanged into a native container.
- `loadwise agent history` accepts `--json` as a no-op, and unknown flags or checker names report a usage error with exit code 2 instead of the unexpected-error crash-report text.
- Accept saved check and fix report paths from `loadwise agent pending` directly in `loadwise agent verify`.
- Use proved Angular bootstrap and provider configuration to keep OnPush suggestions scoped to the affected application.
- Account for proven local async fallback helpers before reporting an unhandled rejection in a timer or event callback.
- Reliability rule `async-promise-executor` no longer flags an async executor whose whole body is one `try` whose `catch` calls the executor's `reject` parameter on every path, because every failure already settles the outer promise.
- Recognize the explicit crash-reporting opt-in after loadwise check.
- Combined JSON checks report an incomplete status and exit code when a failed checker returns no usable report.
- `loadwise check --watch` refreshes when a config inherited from outside the project changes, including after switching to a different parent config.
- Let independent Claude edit-hook checkers finish within a shared deadline when one checker hangs.
- Combined checks report syntax skips from reliability's standalone source sweep only under reliability, while configured source skips remain visible to every affected checker.
- Keep schema tooling findings contextual in both engines when a companion project shares the generator file, and show them as normal findings only when that project calls the generator.
- Select a validated base for changed-only Action runs on pull requests, pushes, and merge queues.
- Seed well-known `google/protobuf/*.proto` declarations and only mark Protobuf comparisons incomplete for unresolved imports that affect changed field types; match renamed OpenAPI path parameters by template position and prefer matching media types across revisions.
- Preserve complete corpus benchmark results from individual checkers when another checker in the same combined scan reports incomplete coverage.
- Saved corpus reports retain incomplete coverage when a scanner exits abnormally after writing JSON. Replaying those reports cannot count the affected checks as complete.
- Keep credentialed CORS warnings when a deployment mode is unset or the guard does not prove development. A local `const` flag initialized with an explicit `process.env.NODE_ENV === 'development'` check still proves development.
- Trace CRLF-sensitive line comparisons from deferred fs read promises and text delivered to Node fs callbacks.
- Report CRLF-sensitive exact comparisons on file lines extracted by array destructuring after a bare newline split.
- Avoid C# Process.Start findings for an inline literal executable and static argument list when shell execution is explicitly disabled.
- Report proven cookie credential use on Express routers when a parent application installs cookie middleware before mounting the router.
- Follow a router returned by a locally imported provider factory when its parent mount and cookie middleware cover every possible provider path.
- Keep those routes contextual when project middleware, such as `app.use(requireSameOrigin)`, is mounted on the app or router before them, since it may be a hand-written CSRF check.
- Dependency advisory scans no longer count the project's own Cargo crates, path dependencies and Bun `workspace:`, `link:` and `file:` packages as skipped identities, so they no longer block `--write-baseline`. Replaced, git and private-registry identities still do.
- The duplicate-implementation fix keeps `async` on the shared function it creates from identical private async methods, so a body that awaits no longer fails the type-check guard.
- The after-edit hook checks edits in a workspace package that has its own `package.json` when Loadwise is installed at the workspace or git root, instead of exiting silently. It never uses an install above that root.
- Saving a newly introduced language refreshes editor checker discovery in clients without filesystem watching. Further saves reuse the cached inputs.
- Reload external Loadwise configuration and dismissal changes when an editor runs the manual rescan command.
- Combine compatible named import additions when applying independent editor fixes together.
- The language server sends one code lens refresh after the last folder finishes scanning, instead of one for every folder or checker that finishes at a slightly different time.
- Show actionable retry information when an editor extension release or asset is pending or rate limited.
- `loadwise editor setup --editor windsurf` finds Windsurf's renamed Devin editor (`devin-desktop` launcher, `Devin.exe`), and `--editor devin` is accepted as an alias. A missing editor launcher is now reported as a usage error that suggests installing the editor, adding it to `PATH` or choosing another `--editor`, instead of an unexpected error pointing to a manual VSIX install.
- Opening and closing editor tabs rebuild only affected diagnostics, and a multi-folder settings change refreshes the combined diagnostics and code lenses once.
- Editor clients watch explicitly configured project files with custom names and replace their subscriptions when settings or workspace folders change.
- Transaction, payment idempotency and session-store checks only treat a spread as setting an option when its source statically provides that key. Falsy values now count as unset, so `{ session: null }`, `{ lock: false }` and `{ idempotencyKey: '' }` now report. The session-memory-store check now also reports an explicit express-session `MemoryStore`, and skips options that use `__proto__` or are referenced elsewhere (passed on, shorthand, exported).
- `loadwise perf` on the default/native engine now honours `allowNoSourceFiles` for Vue-only projects (including `"files": []` and configs without `allowJs`), avoiding unexpected errors or fallback notes.
- The JS engine's shared `DocumentRegistry` now bounds live compiler-settings buckets to two LRU keys, preventing unbounded declaration AST memory growth across large monorepos with distinct `tsconfig.json` settings.
- Editor quick fix and fix-all now map lines from the saved snapshot on dirty buffers instead of searching ±200 lines by text, so editing a flagged line no longer applies a stale fix to a different identical line nearby.
- Stop reporting `escape-replace-incomplete` for a quote replacement returned from an inline or constant JSON.stringify replacer (arrow or function, including conditional returns), since the final JSON encoder escapes backslashes. A replacer that is also called directly or exported still reports.
- Keep following an already escaped backslash through a map callback that returns its element with only backslash-keeping edits (a `slice(0, k) + slice(k)` split, trimming, or replacements that cannot match a backslash) and past conditional rewrites of the same kind, so a serializer that escapes backslashes first no longer receives an `escape-replace-incomplete` finding for its later delimiter pass.
- Keep missing-backslash warnings when an array mapper may replace or cut previously escaped text.
- Keep comparison-only replacements and verified JSON.stringify inputs out of the missing-backslash diagnostic.
- Track explicit Express response content types when checking reflected HTML. Report direct request fields in explicitly HTML `send` and `end` calls by default, and keep uncertain `send` flows contextual.
- Large projects scan faster with the TypeScript 7 native engine. The first symbol lookup in a file now resolves the callee and the method receiver of every call in that file in a few batched compiler requests. Previously each one was a separate request. On the n8n monorepo this cuts compiler round trips from about 1,060,000 to 226,000 for `loadwise perf`. Findings are unchanged.
- Large TypeScript projects scan faster again. The per-program import inventory behind the schema-tooling check now runs only when a performance scan of a single project without references can use it, and resolves all import specifiers in one compiler request, so `--only a11y` and projects with references no longer pay for it. Findings are unchanged.
- Scans of a monorepo with many tsconfig files are faster again: the native engine lists the workspace packages, their source entries and their installed links once per scan instead of once per config. Findings are unchanged.
- Recognize exact membership in a local read-only Map whose literal keys are portable filename components.
- Apply selected unused named-export removals together when the selection covers the entire local export list, preserving the empty module marker.
- Keep independent automatic fixes eligible when another file fails binding validation.
- Keep findings available when automatic fix builders fail, report affected rules without source details, and retry a failed builder load on the next scan. Bulk fix mode exits with status 2 when the builder registry is unavailable.
- Record Windows orphan-cleanup `$ended` timestamps after `Stop-Process` so descendants spawned mid-teardown are still caught on the next cleanup round, start AI review rotation from a trusted default-branch workflow when a same-repository PR check is requested, and document the corpus scan improvement rule in `AGENTS.md`.

Windows orphan cleanup waits for the stopped process before recording its exit time and rechecks the process inventory for late children. Watch-worker cleanup allows more time on busy Windows runners.

- Follow a GraphQL list parent's key through short project service chains to recognized database and HTTP calls.
- Recognize the synchronous grouping callback in built-in `Object.groupBy` and `Map.groupBy` calls.
- Very large single `tsconfig.json` projects, such as one config that lists tens of thousands of files, no longer run out of memory in `loadwise sec` and the other source checkers. When a config holds more than about 24 MB of source, its files are analysed in several programs grouped by package, and each program is released before the next. Cross-file findings between batches can be missing, so the run prints a note and lists the config in `batchedConfigs` of `--json` output and in a SARIF notification. The note does not change the exit code. Smaller projects are analysed as before.
- The iframe title check skips frames hidden by certain literal CSS on the iframe itself while continuing to report visible unnamed frames.
- Require JDBC statement evidence before reporting Java execute-family calls inside loops.
- `js-yaml-unsafe-schema` no longer goes silent when js-yaml is not installed: it judges the call as js-yaml 4 and reports an explicit `DEFAULT_SCHEMA.extend(...)` schema with the js-yaml-js-types aggregate, an API only version 4 has. Other forms still need the installed version.
- A `package.json` saved with a UTF-8 byte order mark, as some Windows editors do, is now read everywhere loadwise reads one. Before, several checks treated it as unreadable: the `bcryptjs` to `bcrypt` site fix offered no edit, and the manifest checks behind reliability and security rules lost what it declares.
- Skip one-off migration clones and intentional wire serialization, and offer a structural clone edit only for proven plain JSON literals.
- Recognize intentional JSON wire conversions through local MongoDB group-key projections and explicit conversion comments while continuing to flag repeated plain-data clones.
- Reduce false positives from `json-stringify-in-loop` on per-item output records, global `fetch` request bodies and console diagnostics just before an escaping throw.
- Recognize composed Knex SQL when a dependency member carries a direct Knex type annotation and the package types are unavailable.
- Knex raw-text detection now recognises `<dependency>.knex.raw(...)` when the dependency is untyped, such as a destructured plain-JS constructor parameter. Annotated receivers and bound-value calls behave as before.
- Security taint rules now treat Koa middleware exported from route modules, such as `export const show = async (ctx) => { ... }`, as request handlers when the body uses the context the way only Koa does (`ctx.request`, `ctx.body =`, `ctx.status =`, `ctx.redirect()`, `ctx.throw()`), so `ctx.request.body`, `ctx.params`, `ctx.query`, `ctx.cookies.get()` and `ctx.get()` reach command, SQL, path, SSRF and redirect sinks. `ctx.request.rawBody` and `ctx.request.search` are also request data.
- The DOM layout thrashing check gives contextual advice for proven binary searches whose next text prefix depends on measuring the current one.
- Explain how to select supported review and fix history storage when the configured path is linked.
- `node-event-listener-leak` no longer reports a listener added in a top-level `for...of` over an array literal (or a `const` bound to one) whose elements are distinct emitter bindings, because each emitter receives one listener once. Loops over dynamic collections, a single emitter, repeated emitters or inside a function are still reported.
- `node-event-listener-leak` no longer reports `this.on(...)` or `this.addListener(...)` inside a class that has no base class and defines that method itself, because the call goes to the class's own registry rather than an event emitter. Classes that extend an emitter or inherit the method are still reported.
- Keep non-Error throw diagnostics quiet for locally consumed parser sentinels that never escape the nearest fallback catch.
- Keep repeated array lookups actionable when both collections are independent function arguments, even when a collection has a configuration-like name.
- Maintainability scans no longer skip as unparsable Go files that pass an expression to `new` (Go 1.26 `new(expr)`, such as `new("dev")` or `new(time.Now())`), Kotlin files with annotated function types such as `@Composable () -> Unit`, or C files and headers with GNU `__typeof__(&name)`. The bundled parsers do not accept these yet. Loadwise now retries the file with a same-length stand-in for each construct and reports on the original text. A type-only argument such as `new([]byte)` is left as it is, so a composite literal such as `new([]string{"a"})` still marks its file as unparsable.
- `unguarded-boundary-access` no longer flags built-in prototype reads on present `package.json` primitives/arrays (such as `pkg.version.split('.')`, `pkg.name.length`, `pkg.keywords.includes(x)`) or poisons later manifest reads after non-mutating inspections like `Object.keys(pkg.scripts)`.
- `explicit-any` no longer reports `...args: any[]` in mixin constructor types (`new (...args: any[]) => T` and construct signatures), which TypeScript requires under TS2545.
- Avoid listener leak warnings for elements a render creates through a mapped list and gives one listener each, while shared, mutated or nested lists keep their findings.
- `agent init --mcp off` no longer deletes `.codex/config.toml` when the `[mcp_servers.loadwise]` table was its only content. It removes only that table and keeps the file, as it already does for the JSON MCP files.
- `rel migrations` checks a project that lists a Postgres or MySQL driver next to a SQLite driver (such as `pg` with `sqlite3` for local development) as Postgres or MySQL, as v0.8.0 did, instead of stopping with exit code 2. A stderr note names the chosen dialect; pass `--dialect sqlite` to check the migrations as SQLite.
- `mongoose-missing-lean` again reports calls to a repository wrapper that builds a Mongoose query in a variable, awaits it, null-checks the document and only calls `toObject()` on it, as in `if (!data) return null; return data.toObject();`. A wrapper that saves or otherwise uses the document is still not reported.
- Reuse awaited types, contextual types, and named property lookups within the same native TypeScript program.
- Validate parallel read groups and folder boundaries in the published Loadwise configuration schema.
- Entry-point paths read from tool configs (mocha, jest and other config files, an ancestor monorepo's package.json `workspaces` or pnpm-workspace.yaml, and drizzle schemas) use the shared glob dialect. Nested brace alternatives such as `{unit,{e2e,smoke}}` now expand fully, a character class no longer matches a slash, and a pattern with an invalid class such as `[z-a]` matches that text literally instead of matching nothing. Config `ignore`, `overrides` and workspace patterns are unchanged.
- Compare project-local OpenAPI JSON references against the correct Git snapshot, including external schema edits when the entry document is unchanged. Report affected comparisons with unresolved references as incomplete.
- `loadwise rel contracts` still detects breaking OpenAPI response changes when an earlier media type omits its schema.
- Keep required per-item console serialization and already-resolved batching results outside redundant-work warnings.
- Match PostgreSQL `VALIDATE CONSTRAINT` to an active `NOT VALID` add on the same table and within the same transaction.
- Read pnpm workspace package globs from YAML flow sequences as well as block lists.
- `polyglot` now batches file arguments within OS command-line limits, avoiding `spawn ENAMETOOLONG` on Windows when directories have ignore rules.
- `go-sql-query-in-loop` now requires at least one argument on `database/sql` methods so zero-argument `r.URL.Query()` calls are no longer reported.
- `python-sync-requests-in-async` and `python-blocking-sleep-in-async` no longer flag blocking calls wrapped inside `lambda` expressions passed to `run_in_executor` or `asyncio.to_thread`.
- `unbounded-list-query` and `orm-deep-offset` now recognise upper-bound comparisons (`<=`, `<`, `>`, `>=`) and numeric allowlists across alias variables.
- Keep Go, Java and C# loop concatenation findings focused on string operands and string accumulators. Strings used inside numeric calls, numeric expressions or Go map indexes no longer count as operands of the surrounding addition. Refs #548.
- Explain when the maintainability parser skips an oversized source file and continue to report its coverage as incomplete.
- Recognize literal shell paths and Windows command modes in Go and Rust process diagnostics.
- `switch-not-exhaustive` no longer reports a function whose declared return type admits `undefined` or `void`, such as `MessageDescriptor | undefined`, or an unset variable that is only rendered as a JSX child. A `readonly` literal array imported from another module now narrows the members a private function's switch can receive, as a same-file array already did.
- `unguarded-boundary-access` accepts a guard on the value a `const` alias was read from (`if (res.data && res.data.me) { const user = res.data.me; user.uid }`). A write to one field of a verified `package.json` no longer withdraws proof for a different field.
- `ssrf-redirect-bypass` treats a redirect-like query field set from an imported constant or a template of fixed parts as fixed, and accepts `fetch` options such as `headers` and `body` that change neither the destination nor the redirect policy. Such query-only requests to a fixed origin are now reported at the contextual level.
- Preserve custom Git hooks during dependency installation and avoid changing hooks configuration from linked worktrees.
- Qualify Prisma batching advice when a write consumes an earlier awaited result or its returned row feeds a later awaited operation for the same item.
- `prisma-transaction-client-escape` now reports the outer Prisma client used inside callbacks that run during the transaction: standard array or collection iteration callbacks such as `items.map(...)` passed to `Promise.all`, and immediately invoked functions. Functions that are only stored or returned, and lazy queries that are never awaited, are still not reported.
- The unbounded promise check accepts a fresh local array whose direct pushes have a small fixed total, including pushes in if branches.
- Point editor diagnostics and SARIF to the published rule reference.
- Explain Python's compiled-pattern cache when reporting repeated calls to `re.compile` inside a loop.
- Respect PyYAML safe loaders passed positionally or by keyword, including verified imported BaseLoader and SafeLoader variants, imports from `yaml.loader` or `yaml.cyaml`, and imports inside `try`/`except ImportError` fallbacks.
- Keep per-item database findings when a literal-union item type allows repeated values in a variable-length collection.
- Avoid reporting `react-effect-sets-state-every-render` when a boolean updater negates a local variable that shadows its previous-state parameter.
- Recognize matching React event-listener cleanup when the callback uses a TypeScript type assertion or non-null assertion, or when the branch that adds the listener returns its disposer directly.
- Require a valid recall case, a complete checker scan, and an exact fixture-relative file match before scoring benchmark results. The additional fixtures cover nine distinct checker and rule pairs. They add three performance, four reliability, one maintainability, and one security rule to recall coverage. These counts measure fixture coverage separately from corpus precision.
- `index-redundant-prefix` now applies a later migration's `DROP INDEX` (or `DROP CONSTRAINT`) written as a double-quoted name inside a template literal, so an index removed by a later migration is no longer reported at its original `CREATE INDEX` line. A drop that only appears in `down()` still leaves the finding.
- `a11y-button-missing-name` no longer reports a button whose text a directive or library attribute can render: PrimeNG `label`, ngx-translate `translate`, custom Vue directives such as `v-t`, Svelte actions, Thymeleaf `th:text`, AngularJS `ng-bind`, Knockout `data-bind`, `data-i18n*` and `data-l10n-id`.
- Jinja child templates that use `{% extends %}`, and `{% trans %}` blocks, are read instead of being skipped, so they no longer make `loadwise a11y` or `loadwise check` exit 2 or block `--fix` and `--write-baseline`.
- `a11y-html-invalid-lang` no longer reports build-time placeholders such as `%lang%`, `%VITE_APP_LANG%` and `__LANG__`, or template expressions such as `${locale}`.
- A bare JSX `aria-hidden` counts as `aria-hidden="true"`, so `a11y-svg-image-missing-name` stays quiet on a hidden SVG and `a11y-aria-hidden-focus` sees the hidden subtree.
- `a11y-placeholder-link-action` treats UI-Router `uiSref`/`ui-sref` and ng-bootstrap `ngbNavLink` as link destinations.
- The polyglot `long-parameter-list` check skips test files and decorated Python functions, and does not count annotated Java parameters, C# parameters with attributes, FastAPI `Depends(...)` parameters or Python keyword-only parameters.
- The `tsconfig-strict-disabled` preview, which typechecks the project twice, is built only when a fix is requested with `loadwise maint --fix` or `loadwise fix`, not on every scan. A `tsconfig.json` deleted after the scan now gives no preview instead of an error.
- Unused names from one single-line `export { … }` list share one edit when several of them are selected, so `loadwise maint --fix --only` and `loadwise fix --id` apply them together instead of failing all but the first. Selecting one name still removes only that name. Interactive `loadwise maint --fix` keeps one edit per name, so declining a name's prompt keeps it in the list.
- `a11y-svg-image-missing-name` accepts a nonblank `title` attribute as a name, as axe-core does.
- A tool-config glob such as `src/app/[locale]/**/*.spec.ts` also matches a real `[locale]` folder, so its files are entry points.
- `focused-test-committed` no longer builds a type checker for `.only` on an unknown receiver in a file that never names vitest or mocha.
- `--staged`, `--changed-since` and `--uncommitted` no longer count unchanged lines between two nearby edits as changed when git config sets `diff.interHunkContext`.
- SARIF results and GitHub annotations for a finding without a file, or with a file outside the repository, now point at line 1 of the scanned project's `package.json` (or `Gemfile`), its `loadwise.config.json`, or the repository's `package.json`, instead of the project folder or a `../` path, so GitHub code scanning still shows them. SARIF marks these results with `properties.loadwiseLocation: "fallback"`. When none of those files exists, the result has no location.
- SARIF skipped-file notifications name the file by the same repository-relative path as their location.
- `--staged`, `--changed-since` and `--uncommitted` keep the path of a file that git reports as a pure copy, as they already did for a pure rename.
- A scan cache entry with a missing or damaged header is replaced by the next run instead of leaving that scan uncached.
- A valid scan cache entry is still used when its timestamp cannot be updated, such as on a read-only cache mount.
- When the cache directory or a folder above it is owned by another user or writable by group or others, the scan cache is still turned off, and `loadwise check` now prints one note naming that folder instead of turning the cache off silently.
- A `fix --record-reversal` run that fails and restores every file no longer leaves a receipt listed as planned in history.
- `agent history` reports `enabled: true` only after `agent init` or in an agent session. A single `fix --record-reversal` run no longer turns it on.
- Fold stranded `[Unreleased]` entries and new fragments into existing release headings when re-running `npm run changelog -- <version>`, fail `release-fragments` when `[Unreleased]` is non-empty or the release heading is missing, require `--allow-partial` before `score-corpus --write-scores` overwrites `scores.json` on partial scans, and fail `--scorecard` when `scores.json` labels are stale.
- Avoid listener leak warnings for request-local Node.js file read streams with a matching disconnect cleanup.
- The source checkers no longer stop at a monorepo root's own `tsconfig.json` or `jsconfig.json` when that config leaves workspace packages out, such as a root `jsconfig.json` that excludes `packages`. Each workspace package the root config does not list is now checked beside it, with its own config or the standalone defaults. A root config that lists its packages or uses project references is scanned as before, and `--watch` still follows the single root config.
- `regex-catastrophic-backtracking` no longer reports a bounded repeat closed by a fixed character inside a loop whose turns start with a character nothing else in the loop matches, such as the domain labels of `[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*`. That pattern runs in linear time.
- `async-callback-unhandled-rejection` no longer reports a handler registered with `on(predicate, handler)`, such as a traversal visitor that awaits it. An event name is a string or symbol, never a function.
- `json-stringify-in-loop` treats a throw out of a synchronous array callback like a throw out of a `for` loop: it ends the iteration, so the serialization runs once. A throw in an async callback still counts per item.
- `promise-return-escapes-catch` no longer reports `return Promise.resolve()` or a `Promise.resolve` of a literal, which is already fulfilled.
- `node-event-listener-leak` accepts `removeAllListeners` as listener cleanup, as it already accepted `off` and `removeListener`.
- `unguarded-boundary-access` accepts `_.has(input, 'key')`, `hasIn` and `Object.hasOwn` as key checks, the same as `'key' in input`.
- `jwt-decode-for-auth` treats `decoded.payload.exp` and a presence check of `decoded.payload` on a `{ complete: true }` decode as the housekeeping reads they are, the same as `decoded.exp` and `if (decoded)`.
- Report repeated lookups in route strategy lists as contextual, while retaining actionable findings for lookups over stored records.
- On Windows, git commands that time out or overflow their output limit no longer leave the real git process running after the `git.exe` wrapper is stopped, so the repository folder is not held open.
- Require evidence of a raw pointer before reporting an unsafe Rust dereference. Follow simple local and parameter bindings through shadowing.
- Fix `sec/cookie-missing-security-flags` to recognize intentionally script-readable noncredential JSON metadata cookies with explicit `httpOnly: false` while keeping `secure` and `sameSite` checks independent (#467).
- Security rule `hardcoded-secret` no longer reports self-labelled test placeholders such as `ci-test-file-signing-secret-32-chars-min` (including env fallbacks). Security rule `secret-in-url-query` reports a `token` query parameter with the contextual link-token reason when the handler also reads an `expires`, `expiry` or `exp` query parameter, as presigned URLs do.
- `ssrf-redirect-bypass` reads `maxRedirects`, `followRedirect` and `redirect` from a `const` options object passed by name, such as `axios.request(options)`, when nothing else can change that object.
- `open-redirect` and `ssrf-request-url` accept a parsed host (`new URL(value).hostname`, `.host` or `.origin`) checked against a fixed allowlist with an early return or throw before the original value is used. The allowlist can be a `Set` or array of literals, a literal comparison or an anchored regex listing whole host names.
- Allowlist guards on `String(value)` now protect the value when the checker proves it is already a string, such as the result of a `.filter(...).join(' ')` chain or a local helper returning `String(input)`. A type assertion such as `as string` is not proof.
- Injection rules judge an anchored single-class pattern (`/^[a-zA-Z0-9_.%]+$/`) against the syntax of the sink it protects, in `.test()` guards and in zod `regex` and joi `pattern` schemas. A class without shell metacharacters, quotes or whitespace protects a command; a class without `*`, `(`, `)`, `\` or NUL protects an LDAP filter. Other sinks keep the stricter closed-alphabet check.
- An anchored allowlist pattern that admits `*`, `(` or `)`, such as `/^[a-z*()]+$/`, no longer silences `ldap-filter-injection` or `command-injection`, and one that admits `(`, `)` or a backtick no longer silences `code-injection`. This applies to `.test()` guards, zod and joi patterns and class-validator `@Matches`. SQL identifier checks are unchanged.
- Recognize proven shell token guards and immutable copies of paths with an existing directory containment check.
  Recognize anchored filename guards that require a nonempty ASCII alphanumeric extension.
- Preserve security scanner coverage for shadowed bindings and decoded option names while retaining the safe syntactic fast paths.
- Remove stale JavaScript constructor taint and rate-limit examples from the native security engine's coverage warning.
- `auth-route-without-rate-limit` no longer treats a NestJS handler on a compound token segment such as `queue-token` or `csrf-token` as a credential endpoint when the handler takes no input. `/token`, `/auth/token`, `/oauth/token` and compound token routes that accept a body or other argument are still reported.
- `auth-route-without-rate-limit` no longer reports NestJS auth routes when a project-local limiter is applied with `app.use(...)` to the Nest application in a bootstrap, even when no limiter package is imported. A limiter applied to a different app or router still leaves the finding.
- `path-traversal` follows a same-file helper that returns `null` for any path outside the base directory. A file call whose path comes from that helper is no longer reported when every non-nullish return is contained and the caller checks the result first. A helper with an unguarded return, or a caller that uses the result without the check, is still reported. The containment match also accepts a separator-terminated prefix held in a const (`base.endsWith(sep) ? base : \`${base}${sep}\``).
- `path-traversal` accepts a Windows containment check written with backslashes on both sides, such as `path.resolve('C:\\data', name)` followed by `startsWith('C:\\data\\')`.
- `kysely-scope-unverified` reads `selectFrom('invoice as i')` as the `invoice` table and accepts a scope predicate on the alias.
- When one folder holds more than one of `Cargo.lock`, `deno.lock` and `bun.lock`, dependency advice prints a note naming the lockfiles it did not check.
- A malformed OSV batch answer gives the "unexpected answer" error instead of a raw `TypeError`, and an unreadable YAML file no longer stops the editor or pillar check for security files.
- `loadwise sec` and `loadwise check` list an unreadable or locked YAML or other security input file as skipped and scan the rest, instead of stopping.
- `loadwise sec` and `loadwise check` no longer exit with code 2, withhold the security baseline or block bulk `sec --fix` because of Helm or other templated Kubernetes YAML. Only recognized workloads (Pods and the built-in apps and batch kinds) are reviewed by `kubernetes-privileged-container`; when one needs rendering or cannot be parsed, the scan prints a stderr coverage note and keeps the exit code. Services, ConfigMaps and other resources are left alone.
- A Vue component whose `<template lang="pug">` (or another unsupported preprocessor) contains no `v-html` is no longer reported as a skipped file, so it no longer forces exit code 2. A preprocessed template that does contain `v-html` is still reported as skipped coverage by `template-raw-html-binding`.
- `ssrf-request-url` and `open-redirect` now recognise host-allowlist guards on parsed `URL` objects when the sink receives `url.href`, `url.toString()`, `String(url)`, or `` `${url}` ``, and no longer treat a zero-argument `url.toString()` log call as an escape.
- Taint guards (`includes`, `has`, regex `.test`, literal equality, and type guards) now apply to stable member expressions such as `req.query.dir` and `req.body.theme` in addition to local identifier bindings.
- `service-query-in-loop` can follow an awaited Sequelize scope read when project source proves that the model inherits the scope and read methods and package declarations are unavailable.
- `service-query-in-loop` no longer reports a not-found validation loop that calls a helper only for ids missing from a lookup built from a batched read, when the helper throws on that miss and so makes at most one query. This includes a helper that throws through a call whose return type is `never`, even after other awaited calls in the helper (#1085).
- Keep first-hop origin authorization separate from redirect policy, and make fixed-endpoint requests with encoded query data contextual when no redirect parameter is evident.
- `ssrf-request-url` no longer trusts an SSRF-filtering agent set on a `const` options object that is mutated (`Object.assign(options, ...)`, `options.httpsAgent = undefined`, including from a hoisted function or later in a loop that reuses an options object declared outside it) or aliased (`const alias = options`, passed to an unknown call) before the request, so the finding is no longer hidden. Read-only reuse of the options, logging them and destructuring them keep the suppression, as do writes to fields other than `agent`, `httpAgent`, `httpsAgent` or `dispatcher`, such as `options.headers = ...`.
- Keep operator script output and build-only Vite plugin output out of stray-console findings when the source identifies their execution context. Production handlers in the same module still receive findings.
- Honor an explicit Oxlint `no-console` exception on the next line.
- The TypeScript suppression check ignores directives nested in commented-out code and accepts an adjacent explanation for deliberately invalid type-test cases.
- Narrow incomplete-switch diagnostics using proven direct arguments to unexported top-level function declarations in modules.
- Path traversal and XPath injection no longer report a value that an allowlist check already closed: a regex `.test(...)` guard followed by an early return or throw, or a Joi `.pattern(...)` validation. For path sinks the pattern must be unable to match `/`, `\`, NUL or a lone `.` or `..`, and for XPath sinks it must be unable to match quotes, brackets, parentheses or operators, so a class that allows spaces now counts.
- Taint analysis no longer treats the second parameter of an ordinary function such as `(root: string, args: ...)` as GraphQL resolver input: a parent parameter annotated as `string`, `number` or `boolean` is not a resolver parent.
- Taint tracing of a class field set in the constructor now survives a `this.method = this.method.bind(this)` rebinding, which previously counted as passing `this` to a call and left the field untraced.
- Performance rule `orm-cartesian-include` no longer discards a TypeORM `where` filter because a sibling key is computed (`[column]: true`), so a proven unique child lookup next to it is still recognized. A non-literal value on a unique column is still not treated as proof. Refs #462.
- The Cartesian include check accounts for TypeORM relations constrained by a literal equality on an explicitly unique column.
- Restrict unused-export edits to the usage inventory's proven private candidates, including certain individual names in an export list.
- JavaScript files that run as valid code are no longer skipped as unparsable, so a checker no longer lists them in `skippedFiles` or exits 2 because of them. This covers legacy octal forms such as `'\033'`, `0777` and `08` in a sloppy-mode script (a `.cjs` file, or a `.js` file without `import`, `export` or `'use strict'` outside a `"type": "module"` package), and a type the native engine cannot read inside a JSDoc comment, such as the Closure-style `@typedef {function(): Promise<object>}`. The same forms in an ES module, a class or strict code are still reported.
- Refresh cached checker reports when package-local dependency installs change in a scanned workspace.
- A root directory with a broad JavaScript project config uses a workspace package's own TypeScript configuration for overlapping package sources, so those files are analyzed with their package aliases and compiler options.
- A workspace package without a `tsconfig.json` or `jsconfig.json` of its own, split into `admin/` and `server/` folders that each have one, as Strapi plugins are, is now checked through those folders' configs instead of being noted and skipped. Strapi's `content-manager`, `upload`, `i18n` and nine other packages are now checked. A source under a nested config of any other folder is still noted and skipped.
- A monorepo root config checked beside the workspace packages it leaves out now reports only the files inside the project, as a single-project scan of that folder does, rather than files its `include` reaches outside it.
- JavaScript in a workspace package without a config is now checked when the root `tsconfig.json` has no `allowJs` and its `exclude` names that package. Before, neither the package scan nor the root config's left-out JavaScript sweep checked it.
- `node-event-listener-leak` accepts `removeAllListeners` as cleanup only when it clears the registration's own emitter, and the registered event when it names one.
- `unguarded-boundary-access` accepts `has` and `hasIn` as key checks only from lodash or underscore, plus `Object.hasOwn` and `Reflect.has`. Any other function named `has` no longer hides an unsafe access.
- `jwt-decode-for-auth` reports an unverified `exp` claim that an auth function returns or branches on, such as `return decoded.payload.exp > Date.now() / 1000`, unless the function also verifies the token. Elsewhere `exp` stays a housekeeping read.
- `promise-return-escapes-catch` keeps the `Promise.resolve(literal)` exemption to the global `Promise`, not a local binding of that name.
- Resolve the bundled quickstart sample from npm workspaces and standalone installs.
- Explain how to install a shared Git hook or configure checkout-local hooks when setup runs in a linked worktree.

## [0.8.0] - 2026-12-02

### Added

- Accessibility flags keyboard focus stops hidden from assistive technology by `aria-hidden="true"`. Vue scans keep reading after tag-like text in comments and attributes. Inline Angular scans recognize aliased and namespace Component imports and ignore unrelated decorators.
- `db-pool-client-not-released` flags local PostgreSQL and MySQL promise pool checkouts that can leave without returning their connection to the pool.
- Security checks now report request data interpolated into LDAP search filters (`ldap-filter-injection`).
- `pg-advisory-lock-session` and `pg-listen-session` flag visible PostgreSQL session locks and subscriptions whose connection can be returned to its pool without cleanup.

### Fixed

- Accessibility checks distinguish false native JSX properties from explicit ARIA false values, recognize blank autocomplete and disabled viewport scaling, and skip propagation-only Svelte block handlers. HTML missing-type suggestions preserve the authored case of the button tag.
- Accessibility checks identify missing-language findings in test data fixtures and describe zoom restrictions in known frame head fragments in the context of the embedded document.
- Image-map areas without a link stay unreported, image submit buttons receive action-specific alternative-text advice, and custom role buttons are checked separately for focus and keyboard activation.
- Dependency scans recognize CVSS v4 severity, report missing severity explicitly and preserve severity from equivalent OSV advisories linked by direct, shared or transitive aliases.
- Include `checker`, `file`, and `line` in `loadwise fix --json` `notApplied` entries and account for `notApplied` findings in `loadwise agent verify`.
- Read `strictNullChecks` and `verbatimModuleSyntax` from the active TypeScript program in `analyzeFile` even when no `PerformancePolicy` is passed.
- Accessibility checks parse escaped HTML attributes in inline Angular templates and report findings at their original positions in TypeScript source.
- Require a verified `@angular/core/rxjs-interop` `takeUntilDestroyed` import and either an Angular injection context (constructor or field initializer) or an injected `DestroyRef` member before generating `takeUntilDestroyed` cleanup fixes.
- Measure `bench/scanner.ts` module load duration around dynamic `import()` and SQL parser initialization rather than between hoisted static imports.
- Replace the repeated full-list fixed-point scan in `aliasCandidateNames` (`lib/reliability/boundary-access.ts`) with a dependency-indexed worklist queue so alias candidate propagation runs linearly regardless of declaration order.
- The weak-password-hash check preserves prefix-only breach checks and reports fast digests also consumed in full.
- Scans invalidate their cached reports when TypeScript project settings inherited from outside the Git repository change.
- Recognize `locale`, `lang`, and `language` as request-derived cache keys in `unbounded-module-cache` when the cached key retains an unbounded string type.
- Invalidate cached checker reports when an ignored `loadwise.config.json` or `loadwise-baseline.json` in a scanned subproject directory changes.
- Require `.size` or `.length` references to participate in a cap or conditional check rather than telemetry reads to treat a cache as bounded, and include seeded collections in `unbounded-module-cache` analysis.
- Normalize CRLF line endings inside changelog fragments before folding them into `CHANGELOG.md` so multiline fragments do not leave stray `\r` characters.
- Dispatch `loadwise check --help` and `-h` before project directory validation and configuration loading even when `--only` or a target directory is also supplied.
- The Claude edit hook checks accessibility in Angular inline templates when a TypeScript component is edited.
- Classify CLI option validation errors using `CliUsageError` instead of relying only on message text matching in `isExpectedCliError`.
- Give package-specific barrel import advice for Moment and report MUI icon namespace imports in client modules.
- Trim both leading and trailing unchanged text when coalescing import edits so the resulting fix change spans only the minimal modified range.
- Keep native schema tooling findings contextual when a companion JavaScript configuration adds separate inputs.
- Check YAML flow mappings under Compose `environment:` for hardcoded secrets while keeping pass-through variable references quiet.
- Keep scanning same-indent YAML sequence entries under `environment:` in Docker Compose files while still closing the block at the next sibling key.
- Exclude incomplete corpus checker runs (non-empty `skippedFiles` or exit status 2) from `score-corpus` scanned units so skipped files are not scored as detector misses.
- The corpus benchmark preserves saved scores when no units were scanned and fails an explicit precision gate when no labelled true or false positives were measured.
- Withhold `cors-origin-regex-unanchored` automated rewrites when the regex lacks an explicit start/scheme boundary instead of inventing a subdomain/scheme prefix.
- Ignore string dictionary subscript keys inside `csharp-string-concat-in-loop` so numeric dictionary accumulation in C# loops is not misclassified as string concatenation.
- Recognize nullable C# event arguments, qualified stream and connection types, and target-typed disposable construction.
- Cookie-auth CSRF findings use router and middleware bindings and retain uncertainty about external protection.
  State-changing routes that feed request cookies into authentication-service operations receive default findings, including through a statically resolved request-forwarding wrapper.
  Cookie-auth CSRF checks recognize array middleware, csrf-csrf, csrf-sync and Fastify addHook protection. Routers with no recognized mount carry a parent-app caveat, and non-literal mount paths add no cookie scope.
- Include eager decorator metadata type references in the maintainability dependency graph even when the imported binding has no deferred runtime read.
- Dependency advisory reports use the registry identity of npm aliases and locate direct findings at their declared manifest key. Yarn reports keep production-reachable versions visible even when another version is declared as development-only.
- The editor maps saved findings, related locations and hovers to unchanged lines in a dirty buffer and withholds ambiguous changed blocks until the next save.
  Hovers reuse the original saved snapshot for each published finding and the mapping for the current buffer version.
- Dockerfile checks now skip heredoc contents. The reviewed root-user fix can restore an explicit numeric user from the final stage and otherwise leaves the finding for manual review.
- React HTML sanitizer previews require a visible runtime DOMPurify import at the finding location.
- The Claude edit hook finds the local checker when the workspace and edited file use different paths to the same directory.
- Quote Windows paths with PowerShell single-quote doubling in the edit hook's suggested fix command so filenames containing apostrophes do not break command parsing.
- Concurrent editor sessions preserve unrelated dismissals. An overlapping update reports a retryable conflict.
- C# diagnostics use the correct UTF-16 columns in Vim and Neovim buffers identified as cs.
- Dismissing an editor finding keeps other occurrences of the same statement visible.
- Editor dismissals retain their saved path spelling and recognize equivalent filename casing on case-insensitive filesystems.
- The editor shows findings from healthy files when a checker also reports incomplete coverage. Coverage warnings remain available in the language server log.
- Ignore relative `XDG_CONFIG_HOME`, `APPDATA`, `LOCALAPPDATA`, and `HOME` paths during editor setup so generated editor files are never written into the current working directory.
- Editor quick fixes and dismissals follow the selected diagnostic when unsaved edits shift its displayed location.
- Editor watch events recognize equivalent configuration and dependency path spellings on case-insensitive filesystems.
- The editor clears obsolete incremental findings when its TypeScript watcher loses project coverage and shows fresh findings when the project recovers.
- Fixes that add the first named import still produce valid code when whitespace inside the original import changed.
- Attribute each declarator's type annotation and function signature in multi-declarator `export` statements to its own exported binding.
- Insert `app.use(compression())` immediately after unambiguous `express()` app creation before routes, preserving existing compression configuration and imports.
- Verify the effective `root` option of Express `sendFile` and `download` calls before treating the file path as confined, retaining findings for missing, undefined, overwritten, or request-controlled roots.
- Treat `sameSite: false` in cookie and session options as an omitted `SameSite` attribute.
- Mark generated `react-fetch-in-effect-no-abort` cleanup edits as requiring review with cancellation-rejection guidance unless a cancellation-aware failure handler is already present.

A `signal.aborted` check no longer counts as cancellation handling, and a `.then(onFulfilled, onRejected)` rejection callback only counts when `onFulfilled` is absent, because neither covers the abort the generated cleanup triggers.

- Require `autoClose: true` (or returning the stream) before treating `FileHandle.readableWebStream()` as a handoff in `file-handle-not-closed`, and respect `autoClose: false` on `createReadStream`/`createWriteStream`.
- Path checks now keep reporting request-controlled filenames after partial separator checks or filename patterns that permit a dot-only directory name.
- Record each target file's generated fix comment row against its own `target.file` instead of attaching the last target's row to `finding.file`.
- Append a pass-limit explanation to findings still deferred when `writeFixes` reaches the 4-pass convergence cap so they are distinguishable from permanent refusals.
- The unified fix command recognizes help alongside other options and identifies missing or invalid project directory paths.
  Misspelled rule IDs now produce a usage error before any fix scan or write.
- Preserve per-line LF and CRLF terminators on untouched lines when applying fixes to files with mixed line endings.
- Stop upward `tsconfig.json` discovery in `introducedTypeErrors` at the enclosing Git repository root so unrelated parent TypeScript configurations do not influence fix verification.
- Resolve symlinked workspace module targets via `fs.realpathSync.native` so `folder-boundary` enforces boundaries even when TypeScript `preserveSymlinks` is enabled.
- Guard empty `for-of` variable declaration lists in loop data-flow analysis so malformed source does not throw a `TypeError`.
- Redact quoted Windows and POSIX local paths containing spaces from `report-fp` issue URLs.
- React effect and Angular subscription checks match cleanup to the resource it releases. Listener cleanup suggestions preserve capture and skip mutable targets.
- Support nested brace alternatives up to a bounded depth in `globSource` and `createGlobMatcher`.
- Match any non-underscore error binding in `go-defer-before-error-check` so `defer resp.Body.Close()` and `defer rows.Close()` are reported even when the error variable is not literally named `err`.
- Report single-result error discards from Go's `json.Unmarshal`, `os.WriteFile` and typed `database/sql` row scans.
- Scoped `go-sql-sprintf-injection` in Go SQL calls to inspect only the SQL text argument (including after `ctx` in `*Context` methods) so formatting a bound parameter no longer triggers a false positive.
- Avoid suppressing unbatched database/HTTP calls in `graphql-n-plus-one-resolver` just because another relationship in the same resolver uses `DataLoader`, and ignore native `Array.find` / `select` calls with named predicate functions.
- Resolve a hoisted repository-root `loadwise` binary as a fallback in generated workspace pre-commit hooks without leaving the selected package directory.
- Prefix nested project directories starting with `-` with `./` in generated pre-commit hooks and Lefthook instructions, using consistent real-path comparisons.
- Compare parent directory identity case-insensitively on Windows in `hooks/pre-commit.mjs` so fully staged files still sync to the working tree when git runs from an differently cased working directory.
- Retry transient Windows index replacement failures (`EPERM`/`EACCES`/`EBUSY`) in `hooks/pre-commit.mjs` with bounded backoff while preserving primary errors on lock cleanup.
- Show the rule explanation and documentation link on LSP hover even when a finding has no safe rewrite example, suggestion, or fix.
- Treat self-closing `<svg/>` and `<math/>` tags as closed in `htmlScriptEntries` so subsequent `<script>` entry points remain reachable while nested foreign-element scripts stay inert.
- Redirect checks use the HTTP client binding and its actual configuration argument, including Axios POST options. A comment mentioning an allowlist no longer hides a finding.
- Combining import fixes now leaves earlier unchanged lines available to independent edits.
- Scope `interval-not-cleared` clearance and `.unref()` matching to the owning class, receiver, or variable declaration instead of matching property names file-wide.
- Keep `interval-not-cleared` checks active when a file only imports frontend frameworks via type-only imports.
- Require actual disposal (such as `close()`), try-with-resources, or ownership transfer in a Java `finally` block before suppressing `java-resource-without-try`.
- Resolve `jwt-weak-secret-literal` constant identifiers through their actual lexical scope instead of matching unrelated declarations by name.
- Restrict `jwt-weak-secret-literal` to calls resolved to supported JWT libraries (`jsonwebtoken`, `jose`, `@nestjs/jwt`, `hono/jwt`) so unrelated local `verify` or `sign` helpers stay quiet.
  NestJS `JwtService` calls are checked only through `options.secret`, so a string payload is not treated as the signing key.
- JWT verification previews use signing calls from jsonwebtoken with the same resolved key binding. Authentication code using decoded tokens now asks for manual review of the issuer, key and verification API.
- Recognize aliased `jsonwebtoken` / `@nestjs/jwt` `verify` imports before `decode` in `jwt-decode-for-auth`.
- Discover sibling workspace packages from a Lerna monorepo root (`lerna.json`) even when the root directory has no `package.json`.
- Security checks follow selected defaults, fixed-position rest arguments and block-local object destructuring assignments when tracing request input.
- Uncaught CLI failures print a local diagnostic to stderr when crash reporting is enabled, even when the report cannot be delivered.
- Page `loadwise.showDismissed` action buttons in groups of ten with `Next`/`Previous` navigation so any individual dismissed finding beyond the tenth can be restored without restoring all.
- Force standard `a/` and `b/` diff prefixes when reading Git changed-line ranges so repositories with `diff.noprefix` or `diff.mnemonicPrefix` resolve paths accurately.
- Include `tsconfig*.json` and `jsconfig*.json` files when collecting Git changed-line ranges for maintainability scans.
- Staged and changed-since maintainability checks preserve destination paths across Git prefix settings and file renames, and include changed lines inside multiline TypeScript strictness settings.
- JavaScript and TypeScript maintainability scans honor all five configurable rule thresholds and file overrides, including for changed files and worker scans.
- Avoid splitting UTF-16 surrogate pairs across `loadwise_read_report` page boundaries.
- Normalize Windows backslash separators, bracket classes, and negation exclusions in Mocha and config entry-point globs.
- The security checker recognizes shorthand MongoDB filter operators and checks document predicates inside an element match while preserving literal equality matches.
- Follow Mongoose query modifiers such as `.session()`, `.where()`, and `.collation()` in `unbounded-list-query` so chained `.limit()` bounds and `.exec()` endpoints are recognized accurately.
- Avoid recommending `.lean()` on returned or serialized Mongoose documents when instance methods (such as `validate()` or custom methods) or schema virtuals are used.
- Remove all lines of a multiline forwarded `export type` statement when eliminating an unused forwarded type re-export.
- Insert MySQL online DDL options before trailing comments and verify that the revised statement contains active `ALGORITHM=INPLACE` and `LOCK=NONE` clauses.
- Keep the project's runtime evidence when the native scanner translates legacy TypeScript options.
- Cached checker runs track the selected subproject’s ignored Loadwise configuration and baseline, and read the contents of explicitly named configuration files reached through a symlink.
- Apply the owning workspace folder's `loadwise.severity` setting to findings reported by a parent scanner.
- An empty platform cache environment variable falls back to the user's cache directory for scans and dependency advisories.
- Recognize `Promise.allSettled` on safe iterables and two-argument native `Promise.prototype.then` calls with literal-return handlers as non-rejecting awaits in `test-cleanup-after-await`.
- Dependency advisory scans honor npm shrinkwrap precedence and include packages installed beneath workspace directories, with direct findings linked to the declaring manifest.
- Ignore `readOnly: true` properties when checking for newly required OpenAPI request body inputs.
- Use the configured `rules.orm-deep-offset.options.maxOffset` (including per-file `overrides`) in `orm-deep-offset` comparisons and messages.
- Dependency upgrade suggestions check the proposed npm version against every affected range and explicit version in the advisories. The checker withholds the command when the records cannot establish an upgrade.
- Treat omitted `resourceSpans`, `scopeSpans`, and `spans` fields in OTLP trace exports as empty arrays while continuing to reject invalid field types and malformed members.
- Canonicalize nested `kvlistValue` entry order when computing OTLP resource identities so equivalent map-valued resource attributes merge across batches.
- SARIF uploads from separate package directories now have distinct code-scanning categories. Repository-root scans keep their existing category for each checker.
- Preserve completed API contract findings in the reliability report when the parallel source checker fails.
- Security checks retain request provenance through recognized schema parsers with unproven output constraints, including transformed strings and undeclared fields preserved by loose Zod objects.
- Keep dotted PostgreSQL schema and relation names distinct in catalog findings, plan lookups and schema snapshots so that index recommendations identify the correct relation.
- Recognize `pg.escapeIdentifier` (including aliased imports and local re-exports) as a safe identifier fragment in `pg-dynamic-query-text`.
- Capture inline `FOREIGN KEY` and `CHECK` constraints on PostgreSQL `ADD COLUMN` operations so `migration-constraint-not-valid` reports non-null/computed foreign keys and inline checks while keeping nullable default-free foreign keys clean.
- Ignore PostgreSQL `InitPlan` and `SubPlan` auxiliary children when identifying the single primary child of a `Limit` node in execution plans.
- Recognize incrementing `$N` placeholder lists built with `Array.from` or `Array.prototype.map` in `pg-dynamic-query-text` when values are passed as separate bind parameters.
- Parse YAML flow maps (`{ ... }`) in `parseYamlMaps` so pnpm importer and snapshot dependencies written in flow syntax retain production reachability and manifest attribution.
- Apply configured `ignore` globs relative to the config directory before parsing polyglot inputs across `perf`, `rel`, and `sec` polyglot commands.
- Reliability and security polyglot scans now report parser failures for supported files and directories.
  Explicit polyglot scans also identify skipped inputs and exit with status 2 when the optional scanner is unavailable.
- Return partial polyglot findings and `skippedFiles` metadata when `ast-grep` skips individual undecodable files instead of discarding findings from valid files.
- Detect fixed regex compilations inside loops when constant regex flags or options (`re.*`, `Pattern.*`, `RegexOptions.*`) are passed, while leaving dynamic per-iteration options unflagged.
- Require persistent storage outside the repeated owner before treating `??=`, `||=`, or guarded pool assignments as cached in `pool-created-per-request-or-item`.
- Keep PostgreSQL migration relation identities distinct across schemas when checking destructive and locking operations.
- Withhold invalid concurrent-drop SQL for multi-index and `CASCADE` drops while still reporting the lock.
- Check the effective PostgreSQL `lock_timeout` at locking statements, including resets and transaction-local settings.
- Warn again about PostgreSQL migration changes to a table whose `TRUNCATE` was undone by `ROLLBACK TO SAVEPOINT`.
- Stop trusting recorded PostgreSQL column types and `NOT NULL` checks after the same table is changed with or without its schema name.
- Baseline refreshes keep a checker's existing section when its scan skips files. A partial comparison leaves the number of stale findings unknown.
- Use the resolved Prisma model's `@id` or `@@id` primary key fields instead of a hardcoded `id` check in `prisma-distinct-in-memory`.
- Prisma grouping fixes preserve selected fields and only join relation counts on scalar keys that JavaScript can compare by value.
- The security checker verifies that key checks protect object writes and recursive merge operations before treating them as guarded. An ownership test or an unrelated condition now leaves the finding visible.
- Require an unaliased `import requests` binding in the module and exclude calls where a parameter or local assignment shadows `requests` in `python-sync-requests-in-async`.
- Detect materialized list comprehensions in Python `sum([...], start)` and `sum([...], start=...)` calls while preserving generator and sequence-consumer controls.
- Detect PyYAML multi-document loader calls (`yaml.load_all` without a keyword or positional `SafeLoader` and `yaml.unsafe_load_all`) in `python-unsafe-yaml-load`.
- Recognize quoted and static computed property names (`'idempotencyKey'`, `'session'`, `'transaction'`, `'store'`) in payment idempotency, transaction option, and session store checks.
- Verify real React context bindings/types in `react-context-value-recreated` and support React 19 direct `<Context value={...}>` syntax while ignoring non-context lookalike components.
- Recognize boolean toggle updaters (`prev => !prev`) and treat empty-string concatenation (`prev + ''`) as a no-op identity updater in `react-effect-sets-state-every-render`.
- Withhold the generated `react-fetch-in-effect-no-abort` cleanup edit when a conditional or nested effect-level `return` after `fetch()` can bypass cleanup, while preserving early returns before `fetch()` and returns inside nested callbacks.
- Security checks track known nested record writes and null-prototype records, and distinguish an overwritten field from the remaining fields of a request-object spread.
- Require `incr` and `expire` calls in `redis-incr-then-expire` to be reachable on the same execution path, ignoring dormant closures and mutually exclusive branches.
- Trace immutable `const` HTML string bindings when collecting response body parts in `reflected-xss-response` for Express and Koa handlers.
- Regex fixes edit the reported pattern argument inside nested calls. Fixed-pattern checks continue tracing request text after its metacharacters have been escaped.
- Recognize built-in `RegExp.escape`, `.replaceAll()`, and reordered complete metacharacter classes as regex-escaping sanitizers while keeping shadowed or incomplete forms flagged.
- Reliability boundary-access checks now respect guard polarity and distinguish handler exits from returns inside nested functions.
- Track 100%-similarity Git rename destinations in changed-lines mode so `file-placement` checks run on moved files without surfacing unchanged-line findings.
- Resource-release fixes keep hoisted helper functions accessible to earlier callers when adding a try/finally block.
- Allow the RFC 3394 standard `0xA6A6A6A6A6A6A6A6` default IV when using AES Key Wrap (`aes*-wrap` / `id-aes*-wrap`) ciphers.
- Report placeholder-word secret literals in runtime configuration files and `process.env` fallbacks while keeping `.example`/documentation samples and explicit template placeholders quiet.
- Keep generated bcrypt calls bound, preserve structured log fields during secret redaction, and skip type-only lazy import candidates.
- Clamp zero, negative, or missing finding line/column coordinates to positive 1-based integers in SARIF regions and GitHub workflow annotations.
- Align `schema/loadwise.config.schema.json` with `ruleOptionSchemas` so each configurable rule accepts only its own option keys and optionless rules reject `options` in both `rules` and `overrides[].rules`.
- Changed-file scans on the JavaScript and native TypeScript engines retain project declarations for ambient types and module augmentations while reporting only selected sources.
- Recognize unbounded work passed to Promise.allSettled, follow limiter bindings, and distinguish module caches from unrelated names.
- Withhold filename rewrites in CommonJS files and when a local binding would intercept the generated Node path call.
- Regenerate `bench/corpus/scorecard.md` from the current source rule registry so newly registered unmeasured rules are listed explicitly.
- Use byte-aware bounded `stdout`/`stderr` capture in `scripts/score-corpus.ts` and fail explicitly when scanner output is truncated or exits non-zero with empty `stdout`.
- Reject unknown, misspelled, or missing-value CLI options and support `--flag=value` syntax in `scripts/score-corpus.ts`.
- Inspect inline object and array payloads inside replacer-free, unshadowed `JSON.stringify(...)` calls in `secret-in-log`.
- Parse top-level `SELECT` projections past CTEs, comments, and string literals in `sql-select-star-in-query` while preserving `COUNT(*)` exemptions and full-template `LIMIT 1` detection.
- Command safety checks recognize literal shell options behind shorthand and constant aliases, account for later unknown overrides, and treat an empty shell string as disabled.
- Recognize single-return block callbacks in `Array.prototype.map` and `Array.from` SQL placeholder lists.
- Verify that a configured SSRF-filtering agent covers every HTTP/HTTPS transport selectable by the client and URL before suppressing `ssrf-request-url`.
- Ignore empty string literals in `frontend-storage-secret-token` when clearing a web storage key.
- Ignore `console.*` calls in `stray-console` when `console` is locally bound in scope (such as `new Console(output)` or a `console` parameter).
- Follow value-producing arguments on built-in `concat`, `replace`, and `replaceAll` calls during security taint propagation while keeping search patterns and non-builtin methods clean.
- Suppress `json-roundtrip-clone` fixes when `structuredClone` is shadowed, support static bracket `JSON['parse']`/`JSON['stringify']` calls, and support two-step `JSON.stringify` + `JSON.parse` when the intermediate binding has no other uses or intervening effects.
- The security checker preserves whole-object request provenance through the built-in structuredClone.
- Sublime editor setup identifies a stale package link and explains how to restore the registration.
- Require error/fallback wording on comments above `try` before excusing empty `catch` blocks, and flag empty or log-only `Promise.catch` callbacks in `swallowed-error`.
- Compute file-level Jest detection at most once per analyzed test file in `test-cleanup-after-await` rather than re-walking the AST for every in-test `afterEach` registration.
- Check teardown after an await in Jest and Vitest tests with a trailing timeout or options argument.
- Suppress `tls-verification-disabled` on Node `tls`, `https`, and `http2` servers when `requestCert` is false or omitted, and tailor the diagnostic message when `requestCert: true` is set.
- Honor `upload-without-size-limit.maxBytes` from configuration when generating the `MAX_UPLOAD_FILE_SIZE_BYTES` constant in `uploadLimitFix`, falling back to `10 * 1024 * 1024` when omitted.
- Security checks now report redirect helpers with unfinished destination prefixes and JSX links whose protocol check protects only the other branch.
- Clear pending and failed VS Code language client startup state on rejection or deactivation so subsequent workspace or trust events can retry startup cleanly without a window reload.
- Record `.vue` files whose `<template>` uses an unsupported preprocessor (such as `lang="pug"`) as skipped coverage in `scanMarkupFiles` instead of counting them as analyzed, while keeping script-only SFCs unskipped.
- Webhook checks keep independent inserts visible after reads and recognize Drizzle conflict handling on the inserted event ID, and treat an atomic event claim with an empty-result early return as guarding later inserts.
- Closing one spelling of a Windows file URI keeps the remaining open buffer and its diagnostics active.
- Include all supported source extensions in workspace package directory-index fallbacks when dependencies are uninstalled.
- Resolve workspace path selectors via real filesystem paths in `selectWorkspaces` so case-insensitive Windows aliases match the target workspace package while case-sensitive filesystems remain exact.
- Tailor `cookie-missing-security-flags` guidance to the actually missing flags and avoid adding `httpOnly: true` to intentionally script-readable anti-CSRF cookies.
- Recognize base registry identities for Yarn Berry `patch:` protocol dependencies so patched packages retain qualified advisory coverage without emitting definitive unpatched replacement commands.

## [0.7.0] - 2026-11-30

### Added

- Add opt-in crash reporting for unexpected Loadwise errors with sanitized diagnostics. Expected input errors still explain what to correct and exit with the same status.
- Add terminal styling, an agent review prompt, and a command that builds a pre-filled false-positive report.
- Show active finding counts and scan coverage for all five checkers in the corpus scorecard.
- `loadwise editor setup` installs the bundled extension for VS Code-compatible editors or prepares the language client for Neovim, Vim, Helix, Emacs, JetBrains IDEs, Sublime Text and Zed. Other configurable LSP clients can use the executable and arguments from `loadwise editor setup --editor stdio`.
- Associate opt-in CLI crash reports with the published npm release and its Git commits. Matching release builds upload source maps for Loadwise stack frames.
- Report scheduled OpenSSF Scorecard workflow starts and outcomes to Sentry cron monitoring.
- Detect unused private function declarations and remove standalone declarations when safe. Removing the last runtime binding in a mixed import now requires review.

### Changed

- Loadwise now requires Node.js 22.13.0 or later for the CLI and its bundled checkers.
- The CLI groups everyday checks, fixes, and rule explanations in help. Unified fixes accept a project directory, project configuration, workspace selection, changed-line filters, and individual finding IDs. Bare `loadwise fix` previews automatic edits and prints a matching apply command. Use `--apply` to write automatic edits and `--uncommitted` on checks or fixes to select local changes since HEAD.

- Human-readable checks show the active scope and separate finding locations from their explanations. Fix previews show line-numbered diffs, and summaries group proposed edits, applied edits, and findings that need review. The README demo follows a check, preview, apply, and rescan.

### Fixed

- Combined fixes preserve type-only imports and aliases. Imports with attributes or incompatible bindings remain separate when merging would change their meaning.
- Unified fixes recheck a file’s contents before each write or rollback retry so a concurrent save is preserved.
- Keep the PostgreSQL checkout-to-pool fix from returning a client to the pool when the query may depend on session state, including advisory locks and notification subscriptions.
- Unified fix previews show generated edits without loading the project’s Prettier. Applying fixes still honors the project’s formatting configuration.
- React fetch cleanup suggestions now require review of cancellation handling and preserve existing variable bindings. Generated option edits place arguments and properties outside adjacent comments.
- CLI and editor fixes refuse files containing invalid UTF-8 bytes and identify the affected file. Valid UTF-8 files retain their byte order mark and Unicode text.
- Recognize Fastify request lifecycle hooks and aliased or namespaced NestJS route decorators in per-request checks. This lets existing diagnostics catch work such as loading an unbounded list on a request path.
- Combined JSON reports identify accessibility checks that do not apply to a project without frontend sources. Agent verification accepts that skip and reports incomplete coverage when a checker fails or skips files.
- The native performance checker handles omitted elements in array destructuring when analyzing JSON serialization in callbacks.
- The numeric sort-to-reduction fix requires review because sparse arrays and NaN values can change the result.
- Detect Angular RxJS subscriptions that can outlive component destruction when a flattening operator follows teardown. Keep Vue mount warnings visible when an unmount callback is empty.
- The performance checker recognizes a fresh Node.js socket allocated for each loop iteration and deliberate bulk registrations in a listener registry, clearing false `node-event-listener-leak` warnings for these patterns.
- Detect server-only environment reads in Next.js client files when the access uses optional chaining, whitespace or a static bracket key.

### Security

- Update the VSIX packager's development dependency on minimatch to address GHSA-g3hv-75wg-m249.

## [0.6.2] - 2026-11-30

### Added

- Accessibility rules `a11y-link-text-not-descriptive` (a link that only says "click here" or "read more"), `a11y-media-autoplay` (`<video>` or `<audio>` with `autoplay`, and neither `muted` nor `controls`), `a11y-input-missing-autocomplete` (email, phone, name, address and card inputs) and `a11y-heading-level-skipped` (an `h2` followed by an `h4` in one component or file; the first heading in a file is never a skip). All report-only.
- Reliability rule `crlf-unsafe-line-split` flags file text split on a literal `'\n'` whose lines are then compared exactly (`===` against a string, `endsWith`, an end-anchored regex with a literal suffix, `lines.indexOf` or `lines.includes`), because terminated lines keep the `\r` of a CRLF line ending and can change the result of the comparison. It reports at the contextual level only, since LF-only files compare as intended. No fix: split on `/\r?\n/` or normalize the line endings first.
- Security rule `escape-replace-incomplete` flags hand-written string escapes that leave input unescaped: a `replace` with a one-character string or non-global regex pattern that escapes only the first match, and a backslash escape of a delimiter (`replaceAll('|', '\\|')`) with no earlier backslash escape. The rule resolves the built-in string methods and reports findings for manual review.
- A Mintlify docs site in `docs/` with the guides from the README and a page for every rule, kept in sync by `npm run docs:rules`.
- Reliability rule `parse-failure-resets-file` flags a file that is read and parsed (`JSON.parse`, a YAML, JSON5 or TOML parser, or fs-extra `readJson`) inside a `try` whose `catch` swallows every error and falls back to a default, when the same path is written afterwards, because a file that fails to parse is then overwritten with the default and its contents are lost. A catch that checks for `ENOENT` or `SyntaxError`, rethrows, or moves the broken file aside is not reported, nor are cache and temporary files. It reports at the contextual level only, since resetting state the program can rebuild is often intended. No fix: fall back only when the file is missing, or skip the write when parsing failed.
- `test-cleanup-after-await` flags tests that can leave local child processes, servers, workers, watchers, or intervals running when an awaited operation rejects before cleanup.

### Changed

- The build writes compiled JavaScript to `dist/` instead of next to each source file. The `loadwise` command, the GitHub Action and the published package files work as before.
- Scans with overlapping TypeScript projects reuse caller-name text matches when ranking findings.
- `loadwise check --changed-since` runs API contract checks alongside the shared source scan and combines both sets of reliability findings in the same order.
- Clarify npm setup and document how to launch the optional Loadwise language server from editors with a custom stdio client.
- The README, the npm package homepage, the Claude Code plugin homepage and `loadwise --help` link to the documentation at https://loadwise.mintlify.app/. The README and the npm package funding metadata link to GitHub Sponsors at https://github.com/sponsors/IbrahimHafez1.
- Contributors can run `npm run pack:smoke`, which packs the package, installs the tarball into a fresh project and runs the installed CLI (all five checkers, the polyglot rules) and the plugin hook. CI runs it on Ubuntu and Windows when packaging inputs change and on every push to main, and the release workflow runs it before staging a publish.
- The npm package and Claude Code plugin versions are prepared as 0.6.2.
- Prisma fallback analysis reuses workspace package discovery within each source scan on both compiler engines.
- `loadwise fix` makes each new file it creates appear complete in one step on filesystems that support hard links, and still copies it into place where they are unavailable. Neither way replaces a file that already exists.
- Checkers started together reuse the repository input fingerprint. Changes to a Git-ignored `tsconfig.json`, `jsconfig.json`, `pnpm-workspace.yaml` or `lerna.json` invalidate cached reports. A repository whose Git listing includes a gitlink (submodule) or embedded repository directory is scanned without the cache.
- Configless workspace discovery shares one Git listing per repository, retaining package exclusions, ignore rules and linked worktree boundaries. An initialized submodule or embedded repository (a folder with its own `.git`) is listed from its own repository, not from the enclosing one. A nested `tsconfig.json` or `jsconfig.json` still counts when Git ignores it. A folder that Git records with different casing or Unicode normalization is listed on its own.

### Fixed

- The async callback rule leaves fixes with trailing work for manual review, so users can choose how to handle success-only work and cleanup when an await fails.
- `jwt-verify-without-algorithms` recognizes callback overloads and reports literal options that leave algorithms unset.
- `insecure-random-for-secret` follows static bracket access and local const bindings of the built-in `Math.random` while ignoring shadowed `Math` bindings.
- `http-call-without-timeout` follows Axios default timeouts more accurately, so these no longer report a limited request: helper writes to replaced `axios.defaults`, calls to empty helpers before setup, `Object.assign` through a defaults alias, hoisted handlers declared above the setup, constant handlers declared after a load-time call and uncalled functions in multi-variable declarations.
- Refreshed source baselines match JavaScript and TypeScript findings after spacing changes or removal of optional statement-ending semicolons. Literal content and statement boundaries still distinguish findings. Existing baselines keep matching their exact source text. Refresh with the original scope and settings before reformatting to record the new fingerprints.
- The `unguarded-boundary-access` fix is no longer offered when the input supplies the key or target of a write, such as `this._prefs[parsed.params[0]] = parsed.params[1]` or `delete store[req.body.params[0]]`. Optional chaining there turned the crash into a write under the key `"undefined"`.
- The fix adds optional chaining to every read of the same value in the statement in one change, so `use(req.body.params[0], req.body.params[1])` is fixed in one run and a second run changes nothing.
- Corrected the configuration documentation for `rel contracts`, which reads `loadwise.config.json` or the file named by `--loadwise-config <file>` and applies `ignore` and the rule levels in `rules` and `overrides`. Included NestJS DTOs can still inherit properties from ignored files.
- `database-error-in-response` reports generic Express error middleware only when the package or workspace declares a recognized database driver or ORM. Responses that expose errors identified as database errors still report.
- Combined scans report each uninstalled TypeScript base configuration once, even when multiple checkers encounter it.
- The `deprecated-node-api` fix for `url.parse()` now replaces the whole callee, including an inline `require('url')`. The reviewable rewrite requires an unshadowed global `URL`, a single simple HTTP(S) literal, and a read of `href`, `protocol`, `host`, `hostname` or `pathname` that keeps its value after normalization. For example, reading `host` on a URL with an explicit default port stays report-only because `new URL()` drops that port.
- Generated `duplicate-implementation` helpers follow clear camelCase filenames in the surrounding folder and preserve matching license notices from the source files.
- Finding IDs distinguish identical flagged lines in differently named JavaScript or TypeScript declarations. If a third declaration contains the same flagged line, the existing copies keep their IDs. Copies with the same declaration path still use numbered suffixes. Existing reports may carry older IDs for duplicates, so rescan before targeting those findings with `--fix --only`. Existing baseline entries still match the same source text.
- Branch and nesting fixes that leave a finding open still offer their code edits and omit the generated source comment. Removing an entire unused import leaves the next statement free of an unrelated fix comment.
- `node-event-listener-leak` no longer reports a listener registered in a `for...of` loop or an arrow-function array callback (such as `forEach`) over a fixed list of string or number literals, either inline or a file-local `const` that is only iterated. `function` callbacks, arrow callbacks that can receive the list itself, and lists that are exported, mutated, passed elsewhere or shared as script globals are still reported. So are these loops inside a request handler (unless they register on a request-scoped emitter such as `req`) or another repeated context.
- `floating-promise` no longer offers an `await` fix inside an async callback given to `.on`, `.once`, `.addListener`, `.addEventListener`, `.prependListener` or `.prependOnceListener`. The emitter ignores the callback's promise, so awaiting there still left the rejection unhandled; these findings are now left for a manual `.catch(handler)`.
- Detect focused tests through wrapped runners and bracket access, and detect effective `only: true` options on recognized runners.
- `http-call-without-timeout` no longer reports an ambient `fetch` called with a number, bigint or boolean, and `switch-not-exhaustive` counts a parameter default of an immediately invoked function when no argument can reach its parameter.
- `http-call-without-timeout` recognizes Axios default-import aliases and static bracket methods. Options such as `timeout: 0` and `signal: undefined` no longer satisfy the rule. When an existing limit can be safely replaced, the fix updates its value in place.
- `http-call-without-timeout` reads a single non-URL argument of a direct Axios call as its config, so the fix no longer appends an argument that Axios ignores. Writes to a shared options object are now read from the syntax tree, including compound, destructured, aliased, `Reflect` and later-in-loop writes, including writes by a helper imported from another project file. The fix is withheld under `satisfies` or a local `AbortSignal` and marks a body supplied through a spread for review. A self-referencing const URL no longer overflows the scan.
- Accessibility rules `a11y-img-missing-alt` and `a11y-iframe-missing-title` report JSX text attributes whose values are omitted at render time. An empty iframe title needs an alternate accessible name.
- Native scans retain reliability findings in files that register mutable uncaught-exception listeners and report Angular loops from external component templates.
- Classify query-only redirects guarded by a configured origin as contextual when the scanner can trace the guard and formatter to the same input. Keep those findings available with `--include-contextual`.
- The language server now picks up `package.json` changes when classifying a file's runtime (browser, server or CLI package), because it restarts its `perf --watch` process when a manifest changes. A standalone `loadwise perf --watch` process re-reads a changed manifest on its next refresh, such as after a source, config or policy edit; a manifest edit alone may not trigger one. Previously a dependency or `bin` change kept the old classification until the process restarted. The cached package profile now records the manifest's modification time and size and is re-read when they change; each manifest is checked once per synchronous analysis pass.
- `react-component-defined-in-component` recognizes React wrapper aliases and resolves returned JSX locals by binding. It ignores nested components referenced only from unused helpers and still detects components rendered by called helpers and callbacks.
- `angular-ngfor-missing-trackby` recognizes static computed template keys and distinguishes an actual `trackBy` binding from local names and quoted text.
- Performance rule `pool-created-per-request-or-item` resolves the driver through its binding instead of the import's spelling: a parenthesized constructor (`new (Pool)()`), a bracket member (`pg['Pool']`), a `const` alias (`const P = Pool`, `const { Pool } = pg`), `import pg = require('pg')` and CommonJS `require` bindings in scripts (`const { Pool } = require('pg')`, `const Stripe = require('stripe')`) are now reported in loops and request handlers, and a route registered with a bracket call (`router['get'](...)`) counts as a request handler. A reassignable alias or a dynamic member is still not taken for the driver.
- Performance rule `llm-call-without-max-tokens` reads the call through parentheses and bracket members (`client['chat']['completions']['create'](...)`), reads a static computed key (`['model']`) and an object literal spread in place instead of staying quiet, and reports a cap that a later spread clears (`...{ max_output_tokens: undefined }`). A local variable named `undefined` no longer counts as an unset cap.
- Performance rule `upload-without-size-limit` resolves multer and the Nest file interceptors through their imports, so aliases (`import { FileInterceptor as Upload }`), namespace members, parenthesized callees and CommonJS `require` bindings are checked. The last write of `limits` and `fileSize` decides, so a spread written before an explicit `limits` no longer hides the finding while one written after it still does, and static computed keys are read. A `limits` or `fileSize` set to `undefined`, `null`, `false` or `''` now counts as missing; `fileSize: 0` is still a limit.
- `json-stringify-in-loop` no longer reports a per-item string saved to a `const` only to be pushed or written, or serialization in a `for...of` iterable. `unbounded-promise-all` no longer reports a declared readonly tuple property of up to eight fixed elements that is mapped or passed to `Promise.all`, directly or through `const` aliases and destructuring. The tuple's length does not cover values read out of it. It covers `flatMap` output only when the callback returns an array literal of up to eight items without spreads.
- `unbounded-promise-all` follows request-derived collections through common array operations while preserving known size bounds. `json-stringify-in-loop` distinguishes repeated serialization from one-time loop setup and recognizes per-item output.
- The Claude Code plugin ships a JavaScript hook that runs directly from a Git marketplace checkout or the npm package. The hook supports both the new and previous CLI locations when looking up the project's installed Loadwise.
- `pg-query-in-loop` recognizes statically named bracket calls on PostgreSQL clients and keeps reporting loop queries when an unrelated bracket call handles ordered input.
- `react-state-mutated-in-place` keeps an alias when all conditional branches give it the same state value and a later awaited mutation can still prove the alias has not been rebound.
- The `regex-from-input` fix is marked for review, so `fix --yes` and `--fix --yes` no longer apply it unattended. Escaping the input turns a search that accepts a pattern on purpose (a wildcard or an alternation) into a literal match, and the fix note and inserted comment now say so.
- Reliability rule `child-process-without-error-listener` no longer accepts an `error` listener that is only added later or never, for example inside a function that is not called, a `spawn` event handler or a `setTimeout` callback. Listeners added in the same tick still count: immediately invoked functions, Promise executors, array iteration callbacks, `Array.from` mappers, local helpers called there or passed to one of these, and constructors and methods run there. A method counts when the call resolves to it, or names it on `this` or on its own object or class. A helper chain too deep to trace is not reported.
- Reliability rule `child-process-without-error-listener` finds `child_process` calls through `require('child_process').spawn(...)`, bracket members such as `cp['spawn']`, and `const` aliases such as `const run = cp.spawn` or `const { spawn } = cp`; a local function named `require` is not taken for Node's. Bracket uses of the child (`child['kill']()`, `spawn(...)['unref']()`) and parenthesized event names (`child.on(('close'), ...)`) are read like their plain forms, and a parenthesized or bracket `exec` callback counts as a callback.
- `react-state-mutated-in-place` sees state through type assertions and non-null assertions (`(items as number[]).push(x)`, `items!.push(x)`, `setItems(items!)`) and reads bracket calls with a literal method name, such as `items['push'](x)`. `next-server-env-in-client` recognizes a server guard wrapped the same way, such as `(typeof window as string) === 'undefined'`.

  It also follows reassigned aliases, and keeps the receiver a mutating call had before its computed keys and arguments ran. To avoid false reports, it counts a mutating array method name only for the built-in method of an array, tuple or typed array (or an untyped value), not a custom method with the same name. It also skips `??=` on an array `length` (or on a literal property that an object-literal `useState` value starts with, when the component only sets that same state back) and replaced state variables. It no longer trusts an alias or state variable after code that may not have assigned it (one arm of `if` or `?:`, a loop, `case`, `try`, callback or the right side of `&&`, `||` or `??`), even where it was reported before. It counts a mutation inside a callback toward a later setter call only for built-in synchronous callback methods such as `forEach`, `Array.from` and `String.replace` (including undeclared ones on untyped values), passed as the argument the method calls (not, say, a `thisArg`), `startTransition`, `flushSync`, `unstable_batchedUpdates`, and work the code awaits through `.then`/`.catch`/`.finally`, `Promise.all`/`allSettled` (inline, or on a `const` list in the very next statement), a promise an inline callback returns to `.then`, or an async IIFE; other callbacks (including unawaited `async` ones, generators, library helpers and array method callbacks on a literal `[]`) are no longer counted. Awaited work reaches the caller only after the wait, apart from what an `async` mapping or invocation does in straight-line statements before its first `await`; a rejection handler does not rely on success, and a deferred setter call is skipped when its state variable may be reassigned first. A name overwritten by destructuring, a loop head or a compound assignment, or a `let`/`var` alias that another function assigns, is no longer treated as the state value, and a mutation in one `case` no longer reaches another that it cannot fall through to. It and `react-effect-sets-state-every-render` also skip a redeclared `var` state setter, and a `let` or `var` setter that is reassigned, unless every reassignment is `||=` or `??=` (which keep a function) or a later statement in a block that is running the call.

- Reliability rule `error-rethrown-without-cause` no longer reports a local class or parameter that reuses a built-in error name (`class Error`, a `TypeError` parameter) or a local `window` holding `Error`, reports `new globalThis['Error'](...)`, accepts a quoted or computed `cause` key (`{ 'cause': previous }`), and no longer treats a callback parameter, nested catch or object key that reuses the caught error's name as a use of the caught error.
- Reliability rule `error-logged-without-stack` reports a catch block whose callbacks reuse the caught error's name for another value, reads `err['message']` as a message-only log, counts `process['exit'](1)`, `(process).exit(1)`, `process?.exit(1)` and an imported `process` module as ending the program, and no longer counts `exit()` on a local variable named `process`.
- Reliability rule `pool-without-connection-timeout` reads the option's value instead of its spelling: `connectionTimeoutMillis` set to `void 0`, `null` or `false` is reported like `0`, a local variable named `undefined` no longer counts as unset, an object literal spread in place (`...{ connectionTimeoutMillis: 0 }`) is searched instead of assumed to set the timeout, a parenthesized computed key is read, and a dynamic computed key (`[key]: value`) written after the option, or with no option at all, may set it, so it is no longer reported.
- Reliability rule `uncaught-exception-continues` finds the listener on `process` imported or required under another name (`import proc from 'node:process'`, `const proc = require('process')`), on bracket calls such as `process['on']('uncaughtException', ...)` and with a parenthesized event name. Handlers that end with `process['exit'](1)`, `process['exitCode'] = 1` or `(process.exitCode) = 1` are no longer reported, while `process.exitCode = void 0` now clears the exit status like `undefined`. A throw inside `promise['then'](...)` or `new (Promise)(...)` no longer counts as leaving the handler, and a local `undefined` or `Promise` is no longer taken for the global.
- The `react-async-effect-callback` and `react-effect-sets-state-every-render` rules recognize React effects called through immutable aliases, destructured CommonJS imports, and static bracket access, including aliases of members on a default React import. They also recognize effect callbacks wrapped in TypeScript syntax, and the render-loop rule recognizes wrapped setter values. Neither rule judges a script-global callback variable declared in another file, which any file can reassign.
- When a unified fix run fails and rolls back, a restored file keeps its permission bits even under a narrower process umask.
- `--fix` on `perf`, `rel`, `sec` and `a11y` writes files the way `maint --fix` and `loadwise fix` do: each write replaces the file atomically, a byte order mark is kept, and a path or link that leads out of the project's repository (or of an explicitly named file's project) is refused for that fix instead of written through. `maint --fix` now also writes atomically and refuses links that lead out of the project.
- File identity checks compare exact file ids, so two different files with large NTFS ids are no longer treated as one: `agent init` could skip adding `@AGENTS.md` to `CLAUDE.md`, and the checks that a pending report or review-history record did not change while opening could miss a swap.
- Combined checks include standalone reliability findings across the scanned directory. Workspace selectors restrict the sweep to the selected configured packages, and an explicit config keeps it near the sources that config covers.
- A workspace root with a `main`, `exports` or `bin` entry has its own JavaScript and TypeScript checked alongside its packages. Configless source discovery leaves nested-config folders to their own compiler settings and blocks fixes when that leaves the selected scan incomplete.
- The compiler engines report missing config root files and continue with the existing sources. Flow syntax skips keep their per-file details in JSON and share one note in the terminal. Other parse errors keep their own file and diagnostic, including in files with an `@flow` pragma.
- `angular-bypass-security-trust` reads bracket calls with a literal method name like dot calls: `this.sanitizer['bypassSecurityTrustHtml'](value)`.
- `frontend-storage-secret-token` and `postmessage-missing-origin-check` read bracket calls with a literal method name like dot calls: `localStorage['setItem'](...)`, `window['postMessage'](...)` and `window['addEventListener']('message', ...)`. A message handler that reads `event['data']` is checked, and one that reads `event['origin']` or `event['source']` counts as checking the sender.
- Detect static bracket access to DOM HTML sinks and trace browser input through static bracket properties and standard library calls.
- Resolve the `process` binding in `client-env-secret-exposed` and recognize static bracket reads in the browser URL sources, router readers, and string methods used by `jsx-javascript-url`. A bracket-access URL protocol comparison guards only the true branch of a direct HTTP or HTTPS equality check.
- Security scans reuse clean taint lookups during cyclic object writes, including when dependencies resolve without finding a source. Discovering a value invalidates provisional lookups so scans can still trace request data through cycles.
- `http-call-without-timeout` reads asserted options, static computed keys, and literal spreads. It recognizes ambient `fetch` declarations and looks for an effective Axios default timeout assignment.
- `switch-not-exhaustive` recognizes wrapped assignment targets and reads or writes in immediately invoked functions. The native engine now classifies plain statements the same way as the bundled engine.
- Source rules use the same classification for tests, fixtures, helpers, and end-to-end tests. This includes conventional spec directories, integration tests, Cypress files, and TypeScript declaration tests.
- Per-file rules judge a file within its owning project, so a directory above the project named `test` cannot suppress a production finding.
- Declared workspaces under `quality/testing` or `quality/environments` retain their helper role when the package is nested more deeply. Production packages outside those workspace paths keep their findings in the default report.
- Workspace declaration edits refresh test context under existing project roots. Playwright configuration and setup filenames count as test helpers.
- Reliability rule `stream-pipe-unhandled-error` skips test sources and fixtures identified by the shared path classifier.
- Reliability checks recognize assignment in ternary conditions, reversed or bracketed loop bounds, invalid `typeof` switch cases, and bracket access to `Number.NaN`. Locally shadowed `NaN` and `Number` bindings are excluded. `floating-promise` recognizes untyped asynchronous `forEach` calls as diagnostic-only when array behavior is uncertain.
- Skip copied bundles and compiled or vendored folders when checking for swallowed errors.
- Recognize a declared undefined result after a function-tail catch in swallowed-error.
- Reliability rule `switch-not-exhaustive` follows immediately invoked functions more closely: a read that an earlier return can skip no longer counts, an async one counts what it runs before suspending (and all of it when awaited), and one that assigns the variable on every `if` path counts as assigning it.
- Rules that follow executed code, such as the Axios default timeout check, no longer treat what an unawaited async immediately invoked function does after `await` as having happened before the next statement.
- `switch-not-exhaustive` no longer treats the arguments of an optional call as always evaluated, and reports a read that runs before the later assignment that used to hide it.
- Code in an `else` branch of an unawaited async immediately invoked function is no longer skipped because the `then` branch awaits.
- Reliability rule `throw-non-error` distinguishes the global `undefined` from a local binding of the same name when checking `throw undefined`.
- Improve TLS option analysis for ordered object spreads and caller-controlled settings, and recognize global code evaluators by their bindings.
- Security rule `tls-verification-disabled` no longer reports a setting in a spread object literal that the enclosing object replaces with a known boolean or no value (a computed key only with true or no value), such as `{ ...{ rejectUnauthorized: false }, rejectUnauthorized: true }`.
- Unified fixes preserve UTF-8 byte order marks and retry an overlapping edit only when it still applies where it was or its original code can be located after the earlier edits. Type checks account for changes staged in earlier passes.
- The `unused-local-variable` fix now needs review before it removes a declaration with a type annotation and a non-literal initializer, such as `const check: Expected = value;` in a type test. The annotation can be a compile-time assignability check, so `fix --yes` no longer deletes it silently. Annotated literals and declarations without an annotation are removed as before.
- `vm-sandbox-escape` recognizes VM module aliases and static bracket access, avoids findings on precompiled `Script` instance calls and calls immediately following a direct replacement of a mutable VM member in the same block, and marks dynamic code whose source cannot be traced for contextual review.

### Security

- `angular-ngfor-missing-trackby` reads a component's `templateUrl` only when the file stays inside the component's Git repository, or inside its project for a standalone scan outside Git. The boundary also applies after resolving symlinks and junctions.
- Text reports, combined check diagnostics, API contract warnings, `--fix` diffs and `fix --handoff` display terminal control characters from scanned files as placeholders (U+FFFD). Newlines, tabs and line-ending carriage returns are preserved. Findings and fix details retain their original text in JSON, SARIF and saved reports.

## [0.6.1] - 2026-11-28

### Changed

- The npm description, keywords and README now cover the React, Next.js, Vue and Angular rules alongside the backend and database checks. The README is shorter: each checker has a summary, its commands and its rule index, with details on each rule's page under `docs/rules/`. No checker behaviour changed.

## [0.6.0] - 2026-11-28

### Added

- **Language server** (`loadwise lsp --stdio`) for any editor with a Language Server Protocol client, such as Neovim, Helix, Zed, Sublime Text, Emacs and VS Code or VSCodium through a generic client; the README has setup snippets. It does everything the VS Code extension did: diagnostics linked to the rule documentation, hovers with the recommendation and the before and after code, **Apply fix**, **Dismiss** and `source.fixAll.loadwise` code actions, code lenses, rescans after saves and watched-file changes through the incremental `perf --watch` process, multi-root workspaces, and the `enabled`, `project`, `cli`, `severity` and `codeLens` settings.
- **Security findings in the editor**: the language server also runs `loadwise sec` (and `sec polyglot` when the folder has Python, Go, Java, C# or Rust), alongside performance, reliability, maintainability and accessibility.
- Dismissed findings are saved in `.loadwise/dismissed.json` at the workspace folder root, so they can be shared through version control; `loadwise.showDismissed` and `loadwise.restoreDismissed` bring them back.
- `react-component-defined-in-component` flags a component declared inside another component and rendered as an element. It is a new component type on every render, so React remounts its subtree and loses its state and DOM.
- `angular-ngfor-missing-trackby` flags an `*ngFor` with no `trackBy` in an inline `template` or a `templateUrl` HTML file, since a list replaced with new objects recreates every item's DOM. `@for` blocks already require `track` and are not checked.
- Reliability rules: `child-process-without-error-listener` (a spawned child process with no `error` listener crashes the parent when the spawn fails), `error-rethrown-without-cause`, `throw-non-error` and `error-logged-without-stack`.
- Performance rule `llm-call-without-max-tokens` reports OpenAI chat completions and responses calls that set no output token limit.
- `pool-created-per-request-or-item` now also covers `S3Client`, `OpenAI`, `Anthropic` and `Stripe` clients created per request or loop item.
- Reliability rules for React and Next.js bugs that break an app at runtime: `react-effect-sets-state-every-render`, `react-async-effect-callback`, `react-state-mutated-in-place`, `react-list-missing-key` and `next-server-env-in-client`. None has an automatic fix.
- Security rule `client-env-secret-exposed`: a secret-named environment variable read with a browser-exposed prefix (`NEXT_PUBLIC_`, `REACT_APP_`, `EXPO_PUBLIC_` with dot access, `import.meta.env.VITE_`, or `PUBLIC_` in Astro projects, SvelteKit `$env/static/public` and `$env/dynamic/public`) is inlined into the client bundle. Publishable, anon and public keys, site keys, DSNs and client ids stay clean. No fix: renaming the variable needs a human.
- Security rule `jsx-javascript-url`: a URL search parameter (`URLSearchParams`, `useSearchParams` from `next/navigation` or React Router, `useRouter().query` from `next/router`), location hash, form field or `postMessage` payload that starts a JSX `href`, `action`, `formAction` or iframe `src` lets a `javascript:` URL run script. It targets React 18 and older and Preact, read from the nearest `package.json` that declares them; React 19 sanitizes these URLs itself, and an unreadable version keeps the rule silent.
- Security rule `next-image-any-remote-host`: `hostname: '**'` in Next.js `images.remotePatterns` turns the image optimizer into an open proxy.
- `switch-not-exhaustive` reports a `switch` over a union of literals or an enum that misses members and has no `default`, when the function then returns nothing or a variable declared without a value is read afterwards.
- `pool-without-connection-timeout` reports a `pg` `Pool` or `Client` created without `connectionTimeoutMillis`, whose default waits for a connection forever.
- `uncaught-exception-continues` reports a `process.on('uncaughtException')` handler that neither exits, rethrows, sets `process.exitCode` nor starts a shutdown.
- Maintainability rules: `focused-test-committed` (`.only`, `fit` and `fdescribe` in test files), `ts-suppression-without-reason` (`@ts-ignore`, `@ts-expect-error` and `@ts-nocheck` with no explanation), `double-type-assertion` (`as unknown as T` and `as any as T`) and `tsconfig-strict-disabled` (`"strict": false`, or `strictNullChecks` or `noImplicitAny` turned off without `strict`).
- `regex-catastrophic-backtracking` now finds polynomial backtracking between a repeat at the edge of a group or loop and a neighbouring repeat over the same characters, such as the trailing `\s*` of `(?:\w+\(\)\s*)+` followed by `\s*$`, or `^\s*` followed by an optional `(?:\w*\s*=>)?`.
- `regex-catastrophic-backtracking` no longer treats a fixed-length cut such as `text.slice(0, 254)` as safe for a pattern that backtracks exponentially; the cut still silences polynomial patterns, where a short input keeps the work small.
- `regex-catastrophic-backtracking` now finds a loop whose body can match one character overlapping the next repeat, such as `^(?:a\s*)+\w+$`, and a failing end inside a group, such as `^a*(?:a+$)`. A repeat under `{0}` no longer counts, and `substring(start, 254)` with a non-literal start no longer counts as a length cap.

### Changed

- Pull requests now add a changelog fragment under `changes/` instead of editing `CHANGELOG.md`; `npm run changelog` folds the fragments into `[Unreleased]` at release time.
- Rule documentation moved from the README tables to one page per rule under `docs/rules/`. `README.md` keeps a generated rule index (`npm run docs:rules`) whose rows link to the pages and keep the `README.md#rule-id` anchors.
- The `mongoose-hydrate-for-to-object` fix, which appends `.lean()`, now requires review: `--yes` no longer applies it without asking, because a lean result skips schema defaults, getters and virtuals.
- SARIF `helpUri` and the language server's rule links now open the rule's own page under `docs/rules/` instead of a README anchor. Links in older SARIF reports still land on the matching row of the README rule index.
- Rule registries (rule ids, impact levels, descriptions, fix examples and the config schema enum) are sorted by rule id, and a test keeps them sorted, so pull requests that add a rule no longer conflict on the end of the same lists.

### Removed

- **Breaking:** `loadwise perf editor init` and `loadwise perf editor watch`, with the generated `.vscode/tasks.json` watcher task and its problem matcher. Anyone using `perf editor` should delete that task and run `loadwise lsp` from their editor instead; `loadwise perf editor` now exits with a message saying so.
- The unpublished VS Code extension under `editor/` and its VSIX packager; the language server replaces it. Its shared modules moved to `lib/editor/`.

### Fixed

- A monorepo package without a `tsconfig.json` or `jsconfig.json` is now checked by the performance, reliability and security checkers with the standalone defaults (ES2022, NodeNext), instead of being skipped with a note. A monorepo made only of such packages is checked too, `--workspace` can select them, and `loadwise fix` no longer refuses to run because of them.
- A package without a config that mixes JavaScript and TypeScript is now checked the same way, instead of skipping the performance, reliability and security checkers. A package whose TypeScript sits under a sub-folder's own `tsconfig.json` is still skipped with a note.
- The injection checks now see request data that reaches a sink through a spread argument, an aliased `eval` or `Function`, shell options held in a variable or spread, a filter or pipeline built in a local variable, a request object spread into a nested filter, `where(path, value)`, a nonliteral `$or` branch, a `string | RegExp` value, bracket notation (`['$regex']`, `text['search']`) and `||=`, `??=` or `&&=`.
- SQL checks no longer treat a project's own `map` or `fill` method, an array changed after its declaration, or a `this['field']` write as fixed text.
- Taint now follows a request object passed to a helper, fields after an object spread, later reassignments of a mutable object, renamed imports, the array argument of a `map` callback, `+=` on a URL and adjacent literal URL pieces; a shadowed `Number`, `parseInt` or `ParseIntPipe` and a negated character class no longer count as sanitizers, and an allowlist check must test the guarded value itself.
- A ReDoS check no longer flags fixed alternatives such as `(?:ab|ac)+`, and a huge literal `slice` end no longer counts as a length cap.
- The performance and security checks no longer skip a project's JavaScript when its `tsconfig.json` does not set `allowJs`. Loadwise now checks those files with the standalone defaults (ES2022, NodeNext) instead of only naming them in a note, so a JavaScript-heavy project no longer reports 0 findings. A `jsconfig.json` beside the `tsconfig.json`, or `"allowJs": true`, still checks them with the project's own settings.
- Injection checks now follow fields written after an object literal (`options.shell = true`, `filter.$where = ...`, `record.name = ...`), `pipeline.push(...)` stages, chained `eval` and options aliases, deeply spread shell options, a local `$or` branch, a spread in a `where` condition and a compound assignment used as the sink argument. A later `shell: false` spread, an argument that a literal spread places after the evaluated one, a reordered constant array and a computed write beside a `#private` field no longer produce findings.
- The pre-commit hook no longer fails with "The command line is too long" on Windows when a commit stages hundreds of files; it now formats and lints them in batches.

## [0.5.1] - 2026-11-27

### Changed

- The GitHub Action's display name is now `Loadwise Check`, for its GitHub Marketplace listing. Workflows keep using `IbrahimHafez1/loadwise@v0`.

### Fixed

- `a11y-clickable-non-interactive` no longer slows to seconds on a template event handler with a long run of whitespace; the patterns that accept propagation-only and empty handlers now run in linear time.
- Stopping `loadwise perf --watch` (or any checker re-spawned with a larger heap) with SIGTERM, SIGINT or SIGHUP now also stops the re-spawned process instead of leaving it running.
- `loadwise --fix` now points to `loadwise fix --yes` and `loadwise fix --all` instead of printing a raw argument-parser error.
- `loadwise fix` in a folder without a `tsconfig.json` or `jsconfig.json` now says so and asks to run it from the project folder or add one, instead of "The Performance scan did not complete".

## [0.5.0] - 2026-11-27

Initial public open-source release of `loadwise` under the Apache-2.0 license.

### Added

- **Five checkers** (`loadwise check`, `loadwise perf`, `loadwise rel`, `loadwise maint`, `loadwise sec`, `loadwise a11y`) covering JS/TS source, SQL migrations, OpenAPI contracts, PostgreSQL/MongoDB query plans, OTLP traces, Dockerfiles, Compose files, and dependency advisories.
- **Native TypeScript 7 (`tsgo`) & TypeScript 6 compiler support** via `lib/performance/engine/compiler.ts`, plus `libpg-query` SQL parsing and `@ast-grep/cli` polyglot checks (`loadwise perf polyglot`, `loadwise sec polyglot`).
- **Execution-context classifier & Taint 2.0** for sharper signal across request handlers, background jobs, CLI tools, and tests, alongside 12 new JS/TS rules and per-rule `options` in `loadwise.config.json`.
- **Autofix v2** (`loadwise fix`) with 24+ new autofixers, import coalescing, Layer-2 TypeScript typecheck verification (`--verify-types`), convergence loop, `--dry-run`, and `--rule` filtering.
- **Tooling & CI integrations:** SARIF 2.1.0 and GitHub workflow annotations (`action.yml`), VS Code task watcher (`loadwise perf editor init`), local MCP server (`loadwise agent mcp`), and Claude Code plugin.
- **Reliability checker** (`loadwise rel`, `rel` in `--only`, `--skip` and `"checkers"`): code that fails at runtime or under concurrency. `loadwise check` type-checks the project once for performance, reliability and security, and prints a `reliability` report between performance and maintainability (also in `--json`, SARIF and GitHub annotations).
- **Accessibility checker** (`loadwise a11y`, `a11y` in `--only`, `--skip` and `"checkers"`): reads JSX from the shared TypeScript pass and HTML files, Vue and Svelte components and Angular templates beside it. Rules: `a11y-img-missing-alt`, `a11y-button-missing-type` (fix marked for review), `a11y-clickable-non-interactive`, `a11y-invalid-aria`, `a11y-missing-form-label`, `a11y-html-missing-lang`, `a11y-iframe-missing-title`, `a11y-positive-tabindex` and `a11y-viewport-zoom-disabled`. `check` skips it with a note in projects without frontend sources.
- Reliability rules: `unguarded-boundary-access` (fix adds optional chaining, marked for review), `assignment-in-condition`, `nan-comparison` and `invalid-typeof-comparison` (both only in JavaScript the compiler does not check), `unreachable-code` (only when `allowUnreachableCode` is not `false`), `loop-index-past-length`, and the resource leaks `file-handle-not-closed`, `query-runner-not-released`, `browser-not-closed` (try/finally fixes marked for review) and `interval-not-cleared`.
- Reliability polyglot rules (`loadwise rel polyglot`): `python-bare-except`, `python-swallowed-exception`, `go-error-discarded`, `go-defer-before-error-check`, `java-resource-without-try`, `csharp-disposable-without-using` and `rust-unwrap-in-production`.
- Maintainability rules: `unused-import` and `unused-local-variable` (skipped when `noUnusedLocals` is on, since the compiler reports them; names starting with `_` are ignored), `stray-console` (server code only; converts to an existing logger, marked for review) and `deprecated-node-api` (`new Buffer()`, `url.parse()`, `fs.exists()`).

<!-- loadwise:release-links:start -->

[Unreleased]: https://github.com/loadwise-dev/loadwise/compare/v0.10.4...main
[0.10.4]: https://github.com/loadwise-dev/loadwise/compare/v0.10.3...v0.10.4
[0.10.3]: https://github.com/loadwise-dev/loadwise/compare/v0.10.2...v0.10.3
[0.10.2]: https://github.com/loadwise-dev/loadwise/compare/v0.10.1...v0.10.2
[0.10.1]: https://github.com/loadwise-dev/loadwise/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/loadwise-dev/loadwise/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/loadwise-dev/loadwise/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/loadwise-dev/loadwise/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/loadwise-dev/loadwise/compare/v0.6.2...v0.7.0
[0.6.2]: https://github.com/loadwise-dev/loadwise/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/loadwise-dev/loadwise/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/loadwise-dev/loadwise/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/loadwise-dev/loadwise/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/loadwise-dev/loadwise/releases/tag/v0.5.0

<!-- loadwise:release-links:end -->
