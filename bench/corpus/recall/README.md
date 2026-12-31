# History recall benchmark

The corpus labels in `bench/corpus/labels/` are sampled from Loadwise's own findings, so their recall only measures
how often Loadwise re-finds what it already reported. A bug Loadwise never reports can never become a label there.
This benchmark measures recall independently: every case is a bug that a real project found and fixed itself, and
Loadwise is scored on whether it reports that bug at the commit before the fix.

## Method

1. **Mine candidates.** `scripts/mine-fix-commits.ts` walks `git log --no-merges` of a clone and keeps commits whose
   subject or body matches a rule-family keyword (N+1, "in a loop", "add timeout", "unhandled rejection",
   "missing await", "memory leak", "event listener", "rate limit", "path traversal", "open redirect", SSRF, CSRF,
   escape/XSS, CVE/GHSA ids, a11y/aria/alt text/label). For each match it records the parent commit and, per changed
   JavaScript, TypeScript, HTML, Vue or Svelte source file (tests, fixtures and declaration files excluded), the
   removed or changed line ranges on the pre-fix side.

   ```sh
   npm run build
   node dist/scripts/mine-fix-commits.js --repo ../loadwise-recall-mining/n8n --since 2023-12-16 --out n8n.json
   ```

   `--keywords <file.json>` replaces the default families with `{ "<family>": { "pillar": "...", "patterns": ["regex"] } }`.

2. **Triage by hand.** Read the pre-fix code and the fix for each candidate. Keep a case only when all hold:
   - the fix corrects a real defect (a bug, leak, vulnerability or accessibility failure), not a refactor, feature,
     dependency bump, test-only change or message that merely contains a keyword;
   - an existing Loadwise rule (`lib/*/rule-ids.ts`, documented in `docs/rules/**`) describes that defect, and the
     pre-fix code has the shape that rule's documentation says it reports;
   - the defect sits in a source file of the commit before the fix, and the recorded line is the line that rule
     would report (the call, element or statement the fix changed).

   Each confirmed case is one entry in `cases.json`:
   `{ repo, url, commit (pre-fix parent), fixCommit, pillar, ruleId, file, line, note }`.

3. **Score a build.** `scripts/score-recall.ts` groups cases by repository and pre-fix commit, adds a full `git worktree`
   of the mining clone at that commit (a whole checkout, not a sparse one: a monorepo package resolves its ORM client,
   repositories and shared helpers from sibling packages, and a sparse checkout hides them and drops findings), runs
   the built CLI `check <package dir> --json --include-contextual --only <checker>` in the nearest `package.json`
   directory of each case file, and removes the worktree afterwards. Worktrees use long paths (`core.longpaths`) and a
   per-build directory, so two builds can be scored at once. A case is:
   - **default** when the case rule reports within ±3 lines of the case line without a contextual reason;
   - **contextual** when the only such match carries a contextual reason (shown only with `--include-contextual`);
   - **missed** otherwise;
   - **not-applicable** when the checker skipped the package (accessibility `no-frontend-sources`); it counts as a miss for recall but is listed apart, with the coverage reason;
   - **scan-error** when the scan, clone or checkout failed or produced no readable report (a checker that crashed
     counts here, never as a miss). The error text is in the result.

   ```sh
   npm run build
   npm run bench:recall-history -- --loadwise .frozen-candidate --mining ../loadwise-recall-mining --out recall.json
   ```

   Options: `--cases a.json,b.json` (default: `cases.json`, `advisory-cases.json` and `sampled-cases.json` of this
   folder), `--limit-per-file <n>` (first n cases of each file, for smoke runs), `--post-fix`, `--mining <dir>`,
   `--out recall.json` (creates a new report in the working directory). For another location,
   use `npm run --silent bench:recall-history -- --loadwise .frozen-candidate --out - > my-report.json`.
   This writes only JSON to stdout.

   Missing clones are created with `git clone --filter=blob:none --no-checkout` from each case's `url`, with
   a failure reported as a scan-error. Cases of the pilot repos reuse `<mining>/<repo>` when its `origin` is the same
   repository; every other repository (the advisory cases) is cloned on demand into `<mining>/<owner>__<repo>`.
   The first checkout of a blobless clone downloads every file of the commit.

4. **Pre/post-fix (`--post-fix`).** In the style of the OSSF CVE benchmark, each case that was found before the fix
   (default or contextual) is scanned again at its fix commit, with the case line mapped through the fix's diff
   (`git diff -U0`). The result per case is:
   - **silent after fix**: the case rule no longer reports near the fixed location;
   - **persists after fix**: it still does, a sign of an imprecise rule that cannot tell the vulnerable shape from its fix;
   - **file-removed**: the fix deleted or renamed the file, so silence proves nothing; left out of the silence rate;
   - **scan-error**.

   The silence rate is silent / (silent + persists). Missed cases are not scanned after the fix (there is no finding
   whose silence could be checked), so `--post-fix` costs less than double.

5. **Covered and uncovered cases.** The advisory and sampled files carry `covered` (the rule that should report the case,
   or `none`). Only covered cases are scanned and scored, so the recall is the honest recall of existing rules.
   Cases with `covered: "none"` are printed as "No rule covers (not scored, not misses)" per pillar and recorded under
   `uncovered` in the `--out` file; they are never counted as a rule's miss.

6. **Intervals.** Per pillar the report gives 95% Wilson intervals for default recall, any recall (default plus
   contextual) and the post-fix silence rate, clustered by repository with `scripts/score-corpus-intervals.ts`.
   Scan errors are excluded from every denominator and shown in their own column.

## Case set

`cases.json` holds 100 cases: 31 performance, 28 reliability, 21 security and 20 accessibility. The passes below added
101; one cal.com case was later removed because `sampled-cases.json` has the same one.

The pilot's 40 cases come from n8n, cal.com, directus, Ghost and immich (manifest URLs), mined from commits since
2023-12-16. Mining used the default keyword families plus a second pass for parallelization, listener cleanup, missing
keys, abort signals, HTML injection and native accessibility wording.

A second pass added 53 cases from commits since 2023-01-01 in documenso, formbricks, PeerTube, strapi, medusa, novu,
outline and trigger.dev, plus more from n8n, cal.com, directus and immich. It targeted performance with extra keyword
families (batching, bulk writes, sync I/O, memory growth, concurrency, "slow"/"optimize") and diff signatures for
per-item queries, linear lookups in loops, unbounded `Promise.all`, Redis `KEYS`, growing caches and leaked
subscriptions. umami, ToolJet, dub and infisical were mined too, but none of their candidates passed triage.

A third pass added 8 cases (7 security, 1 accessibility) from n8n, Ghost, directus and hoppscotch. It mined
directus, strapi, novu, n8n and hoppscotch with security keywords (CVE, GHSA, advisory, sanitize, escape, XSS, injection,
traversal, redirect, SSRF, timing, auth bypass). payload candidates were triaged but none passed.

Candidates whose fix was defence in depth (for example markdown already escaped, or an error description already
sanitized) and shapes a rule documents as out of scope were left out. Examples of out-of-scope shapes are icon
components that may name a button, `void`-marked promises, wrapper components, client-side redirects, 4xx error
responses, custom emitter methods, and fan-outs over small fixed key sets.

## Limits

- Cases come from commit messages, so silent fixes are not sampled, and keyword families bias the mix towards the
  defects projects name explicitly.
- A case counts only its own rule. A different Loadwise rule reporting the same bug counts as missed here; note such
  overlaps in the case `note` instead of adding a second case.
- Scans run without installed dependencies, like the corpus scans, so type-aware rules see the same project shape
  that a fresh clone gives them.

## Independent case sets (not keyword-mined)

`cases.json` is mined with rule-family keywords, so it can only contain bugs of the kinds Loadwise already has rules
for. Two further files use the same case schema (`repo, url, commit, fixCommit, pillar, ruleId, file, line, note`) plus
`source`, `class` and `covered`. `covered` is the rule id that should report the case, or `none` when no documented
rule describes it; `ruleId` repeats the same value (`none` for uncovered cases). Cases with `covered: "none"` are
recall-ceiling data: a scorer should report them separately and never count them as scoreable misses. `cwe` is set on
security cases. `covered` was decided by reading `docs/rules/**` only. Loadwise was not run on these cases. `score-recall` loads them by default and
scores them with the same pre-fix/post-fix procedure as `cases.json`.

### advisory-cases.json (security, 59 cases)

- **OSSF CVE benchmark** (`github.com/ossf-cve-benchmark/ossf-cve-benchmark`, shallow clone, 223 CVE files): 49 cases.
  `commit` is `prePatch.commit`, `fixCommit` is `postPatch.commit`, and `file` and `line` are the first entry of
  `prePatch.weaknesses`. Selection was stratified by weakness class (XSS, command injection, path traversal, zip slip,
  prototype pollution, ReDoS, code injection, SSRF, CSRF, open redirect, insecure randomness, secrets, injection, URL
  scheme, insecure download), one to seven per class, by hand. Excluded: entries whose weakness location did not point
  at the vulnerable statement (for example typed-function, vm2, request, fastify, MQTT.js), minified or vendored files,
  and near-duplicate CVEs of one library.
- **GitHub Security Advisories** (`gh api /advisories?ecosystem=npm&type=reviewed&published=2022-01-01..2026-12-01&per_page=100`
  with `cwes=` set to each of 601, 918, 22, 78, 79, 1321, 1333, 352, 307 and 798; read-only): 10 cases. Only advisories
  with exactly one fix commit on one repository were considered. `commit` is the fix commit's first parent, and the
  vulnerable line was read from the parent file with the GitHub contents API. Many advisory commits were merges, bulk
  changes or docs-only, and were skipped. The CWE-307 and CWE-798 queries produced no usable case.
- Library CVEs often take the tainted value from a function parameter, not from a request. Where a rule is named but the
  source is a parameter, the finding may be contextual or missing; the case `note` says so.
- Counts: 38 with a covering rule, 21 `none`.

### sampled-cases.json (performance, reliability, accessibility, 15 cases)

- Pool: `git log --no-merges --since=2023-01-01` in the 20 clones under `../loadwise-recall-mining` (Ghost, PeerTube,
  ToolJet, cal.com, directus, documenso, dub, formbricks, hoppscotch, immich, infisical, medusa, n8n, novu, outline,
  payload, strapi, trigger.dev, twenty, umami), keeping commits whose subject starts with `fix` (also `fix(scope):`,
  `Fixed`, `Fix:`) with no further keyword: 65,023 commits. The pool was sorted by `(repo, sha)` and shuffled with
  `random.Random(20261216)`; `source` records the pool index.
- Candidates were walked in shuffled order (indices 0 to 2459). A commit stayed when it touched 1 to 3 non-test
  `ts/tsx/js/jsx/vue/svelte/mjs/html` files (8 files at most overall) and changed 40 lines or fewer; 1,239 commits
  passed. Indices 0 to 760 were read in full. From 760 on, a regex view filter (aria, alt, label, timeout, signal, catch,
  finally, Promise.all, transaction, key, listener, pipe, and similar) chose which commits to read; this view filter can
  hide some defect shapes and favours the families listed.
- A candidate became a case when the fix corrects a defect visible in the pre-fix source without running the app (a
  missing handler, leak, race, missing name or key). Logic, styling, copy, type and feature fixes were rejected, which is
  why the yield is low: about 1 in 70 sampled fix commits.
- Counts: 7 with a covering rule, 8 `none` (4 accessibility, 4 reliability).
- Unsure: the dub `floating-promise` case (bare-call shape outside an async function) and the cal.com
  `next-missing-route-metadata` case (a parent layout may supply a title).

### Limits

Case lines for GHSA cases were read by hand at the parent commit; the etherpad line is approximate. The OSSF repositories
are mostly small libraries, so scoring them measures library shapes and not the application shapes of the corpus.
