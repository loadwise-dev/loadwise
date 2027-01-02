<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/brand/loadwise-wordmark-dark.svg">
    <img alt="Loadwise" src="https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/brand/loadwise-wordmark.svg" width="300">
  </picture>
</h1>

[![npm](https://img.shields.io/npm/v/loadwise)](https://www.npmjs.com/package/loadwise) [![check](https://github.com/loadwise-dev/loadwise/actions/workflows/check.yml/badge.svg)](https://github.com/loadwise-dev/loadwise/actions/workflows/check.yml) [![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/loadwise-dev/loadwise/badge)](https://scorecard.dev/viewer/?uri=github.com/loadwise-dev/loadwise) [![OpenSSF Best Practices](https://www.bestpractices.dev/projects/17450/badge)](https://www.bestpractices.dev/projects/17450) [![license](https://img.shields.io/npm/l/loadwise?cacheSeconds=3600)](https://github.com/loadwise-dev/loadwise/blob/main/LICENSE)

**[Quick start](#quick-start)** · **[npm package](https://www.npmjs.com/package/loadwise)** · **[Documentation](https://loadwise.mintlify.app/)** · **[Accuracy](https://github.com/loadwise-dev/loadwise/blob/main/bench/corpus/reviews/0.14.0.md)** · **[Sponsor](https://github.com/sponsors/IbrahimHafez1)**

**Find database and async bugs across TypeScript and JavaScript files.** Loadwise traces N+1 queries from a loop in one file to a database call in another, spots broken transactions and flags failures that can escape an async handler. It runs locally without a config file or API key.

A PostgreSQL transfer can typecheck and still debit one account without crediting the other. Each `pool.query()` can use a different connection, so the updates can run outside the transaction.

```ts
// transfer.ts
import type { Pool } from 'pg';

export async function transfer(pool: Pool, fromId: string, toId: string, amount: number) {
  await pool.query('BEGIN');
  await pool.query('UPDATE accounts SET balance = balance - $1 WHERE id = $2', [amount, fromId]);
  await pool.query('UPDATE accounts SET balance = balance + $1 WHERE id = $2', [amount, toId]);
  await pool.query('COMMIT');
}
```

Try it in a TypeScript project whose `tsconfig.json` includes `transfer.ts`. No running database is needed.

```sh
npm install pg
npm install --save-dev @types/pg loadwise@0.14.0
npx loadwise check --only rel
```

Loadwise flags this transaction by default. The development build groups the two statements into one finding when they share a repair. The published 0.14.0 CLI lists both `BEGIN` and `COMMIT` for the same bug, as shown in this excerpt.

```text
Scope: . (all files)
Checkers: rel

== Reliability ==
[pg-transaction-on-pool] critical (2 findings)
  Why: Each pool.query() can run on a different connection, so BEGIN and COMMIT do not share one
       transaction. Use `const client = await pool.connect()`, run every statement on `client`, and
       call `client.release()` in finally.
  transfer.ts:5:14 #245ca194d514
```

Use one checked-out client for the entire transfer. Preview the edit with the first ID from your report.

```sh
npx loadwise fix --only rel --id 245ca194d514 --dry-run
```

Review the diff. If every query uses the same client and the client is released in `finally`, apply the edit once.

```sh
npx loadwise fix --only rel --id 245ca194d514
```

Rerun `npx loadwise check --only rel` to verify the transaction warning is gone.

[Quick Start](#quick-start) · [Checkers](#what-it-checks) · [Fixes](#how-fixes-work) · [Editors](#editors) · [AI Agents](#ai-coding-agents) · [GitHub Action](#github-action) · [Commands](#command-reference) · [Rule Reference](#full-rule--checker-reference)

> **Pre-1.0.** Rule IDs, CLI flags, the JSON report and the config schema can change in a minor release (see [CHANGELOG.md](https://github.com/loadwise-dev/loadwise/blob/main/CHANGELOG.md)). False-positive reports are the most useful feedback: [open one](https://github.com/loadwise-dev/loadwise/issues/new?template=false-positive.yml).

> **Upgrading?** Run `npm install --save-dev loadwise@latest`, then `npx loadwise --version`. See the [changelog](https://github.com/loadwise-dev/loadwise/blob/main/CHANGELOG.md) for changes since your version. In interactive terminals, Loadwise performs a lightweight version check at most once every 24 hours (`GET https://updates.loadwise.dev/latest.json`) with no code, paths, or commands sent. It is automatically disabled when `CI=true`, `GITHUB_ACTIONS=true`, `DO_NOT_TRACK=1`, `LOADWISE_NO_UPDATE_CHECK=1`, or `--no-update-check` is set, and never waits on the network to exit.

## Quick start

Use **Node.js 22.24.0 or later**. Run these read-only commands from your project folder.

```sh
npx loadwise check                             # scan the project
npx loadwise explain service-query-in-loop     # explore cross-file N+1 queries
npx loadwise explain --list --checker perf     # browse rule IDs
npx loadwise fix                               # preview automatic edits
```

To pin an exact version in the project, run `npm install --save-dev --save-exact loadwise`. Do not install with `--omit=optional`: the scan engine is an [optional package for your platform](https://loadwise.mintlify.app/checkers/performance#engine-package), and Loadwise cannot scan without it. Packages exist for Windows 10 or later, macOS 13 or later and Linux, on x64 and ARM64.

Use `npx loadwise check --uncommitted` to limit findings to locally changed lines. Opt-in crash reporting stays off unless you run `npx loadwise --report-crashes check`, set `LOADWISE_CRASH_REPORTS=1` or configure a valid `LOADWISE_SENTRY_DSN`.

<details>
<summary><b>See a separate performance fix in four screenshots (0.13 preview)</b></summary>

![Step 1 of 4: loadwise check --only perf,rel --all-findings reports one performance finding, array-repeated-membership in products.ts, and zero reliability findings](https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/cli-workflow-1-check.png)

![Step 2 of 4: loadwise fix --only perf --all-findings previews replacing allowed.includes with a Set lookup](https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/cli-workflow-2-preview.png)

![Step 3 of 4: loadwise fix --apply --only perf --all-findings applies the fix, and the next check reports zero findings](https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/cli-workflow-3-apply.png)

![Step 4 of 4: The HTML report shows zero findings across both selected checkers](https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/cli-workflow-4-html-report.png)

Step through it with Previous and Next buttons on the [docs site](https://loadwise.mintlify.app/).

_These excerpts use a local 0.13.0-rc.1 build and one sample project. The `--all-findings` flag includes the lower-confidence membership check. Before applying the fix, verify that the allowed list stays unchanged during the loop._

</details>

### Findings that led to upstream fixes

- When Outline removed a group from a collection, it ran two database lookups per group member. Outline now loads the collection and its memberships once and fetches users in batches of 100. [Loadwise report](https://github.com/outline/outline/issues/14902) · [Merged fix](https://github.com/outline/outline/pull/14903)
- Outline's OAuth flow called `scryptSync` on the request path, blocking the Node.js event loop. The maintainer switched the session hash to HMAC, which uses high-entropy key material. [Loadwise report](https://github.com/outline/outline/issues/14899) · [Merged fix](https://github.com/outline/outline/pull/14901)
- With Node's `--unhandled-rejections=warn` setting, Playwright's CLI could exit with status 0 and no server endpoint when the config file was missing. Playwright independently reproduced the failure and merged a fix. [Case study and reproduction](https://loadwise.mintlify.app/case-studies/playwright-launch-server) · [Merged fix](https://github.com/microsoft/playwright/pull/44451)

### Try it on a bundled example

From a project with `loadwise` installed, copy an example to a disposable file and scan it:

```sh
node -e "require('node:fs').copyFileSync(require.resolve('loadwise/examples/slow.ts'), 'loadwise-demo.ts', require('node:fs').constants.COPYFILE_EXCL)"
npx loadwise perf loadwise-demo.ts --all-findings
```

The example reports three findings. The confirmed `reduce-copy-accumulator` finding shows by default. The other two are hidden by default, so the command needs `--all-findings`. To apply one generated edit, run `npx loadwise perf loadwise-demo.ts --fix --only FINDING_ID` with the ID after `#` in the report. Scan again and delete `loadwise-demo.ts` when finished. The [examples guide](https://github.com/loadwise-dev/loadwise/blob/main/examples/README.md) has an offline exercise and a clean control for each checker, plus a Python scan. In your own application, install dependencies and generate any ORM client (`npx prisma generate`) first, and read the stderr coverage notes for skipped inputs. Start with `--min-impact high` to triage large reports.

### Why use it alongside an AI reviewer

An AI reviewer reads the diff and whatever context fits in its window. An expensive pattern often spans files: the loop is in the changed file, and the query is in a helper it imports. Loadwise loads the whole project with TypeScript's Go compiler, built into its engine, and follows calls between files, so it can report the loop even when the diff never shows the query. Each finding identifies a rule and location. Some also include a proposed edit. A reviewer still needs to check assumptions against callers and tests.

Include both files in the same `tsconfig.json` and install `pg` and `@types/pg`. This example uses `--all-findings` because the helper can run a query, but Loadwise cannot establish how many orders each caller supplies.

`orders.ts`:

```ts
import type { Pool } from 'pg';

export async function loadOrder(pool: Pool, id: string) {
  const result = await pool.query('SELECT id, total FROM orders WHERE id = $1', [id]);
  return result.rows[0];
}
```

`report.ts`:

```ts
import type { Pool } from 'pg';
import { loadOrder } from './orders.js';

export async function buildReport(pool: Pool, ids: string[]) {
  const orders = [];
  for (const id of ids) orders.push(await loadOrder(pool, id));
  return orders;
}
```

```text
$ npx loadwise check --only perf --all-findings
Scope: . (all files)
Checkers: perf

== Performance ==
Performance: Needs review (lower confidence): 1 finding
report.ts:6:43 [service-query-in-loop #683b1ea79177] high
  Why: `loadOrder()` can run a database call while processing an item (pool.query in orders.ts:4).
       Calling it in the loop can repeat this work for multiple items. Consider a batch variant (one
       batched query) and call it once outside the loop only if it preserves branch conditions,
       per-item validation, input order, failure handling and transaction scope. Batch only the ids
       that would take each operation's branch. Check whether later items must remain unattempted
       after a failure.
...
```

This finding has no generated edit because batching changes when a query runs. The example assumes unique order IDs in the database and stable data during the report. Replace the helper with one query, and map the rows back by id so the report keeps the input order, repeated ids and `undefined` for a missing order:

```ts
export async function loadOrders(pool: Pool, ids: string[]) {
  const result = await pool.query('SELECT id, total FROM orders WHERE id = ANY($1)', [ids]);
  const ordersById = new Map(result.rows.map((row) => [String(row.id), row]));
  return ids.map((id) => ordersById.get(id));
}
```

`buildReport` then returns `loadOrders(pool, ids)`, and the same command reports `Performance: 2 files checked, 0 findings.`

## What it checks

Start with performance and reliability for database and async bugs. Loadwise also checks React, Next.js, Vue, Nuxt, Svelte, SvelteKit, Angular, Solid and Lit frontends. Each checker has its own command and a docs page.

- **[Performance](https://loadwise.mintlify.app/checkers/performance)** (`loadwise perf`): N+1 queries, ORM and SQL query integrity, blocking sync calls, quadratic collection loops, framework render and cleanup issues, schema-aware indexes, OpenTelemetry traces, and optional read-only database inspection.
- **[Reliability](https://loadwise.mintlify.app/checkers/reliability)** (`loadwise rel`): transaction-client escapes and unfiltered writes across ORMs and SQL drivers, unreleased checkouts, unhandled rejections and swallowed errors, missing HTTP and pool timeouts, idempotency keys, migration lock risks, and breaking OpenAPI changes.

Additional checks cover code structure, security and accessibility.

- **[Maintainability](https://loadwise.mintlify.app/checkers/maintainability)** (`loadwise maint`): deep nesting, branch complexity, duplicate implementations, dependency cycles, and declared architecture boundaries.
- **[Security](https://loadwise.mintlify.app/checkers/security)** (`loadwise sec`): request-to-sink injection, auth and crypto flaws, exposed secrets (including client bundles), unsafe HTML and URLs, Docker and Compose checks, row-scope verification, and optional `--online` advisories.
- **[Accessibility](https://loadwise.mintlify.app/checkers/accessibility)** (`loadwise a11y`): missing alt text, unlabelled controls, non-interactive click handlers, invalid ARIA, and missing page language in JSX, HTML, Vue, Svelte and Angular templates.

Some performance and reliability rules also cover Python, Go, Java, C#, Rust, Ruby, PHP and Kotlin through `polyglot` subcommands. See the [rule reference](#full-rule--checker-reference) and [individual guides](https://github.com/loadwise-dev/loadwise/tree/main/docs/rules).

**Accuracy on reviewed examples.** Across 31 development repositories, Loadwise 0.14.0 found 950 of 1,361 known problems. Of 985 default findings matched to reviewed cases, 35 were false positives. That gives 96.45% precision and 69.80% recall across performance, reliability, maintainability and accessibility. The [per-rule report](https://github.com/loadwise-dev/loadwise/blob/main/bench/corpus/reviews/0.14.0.md) shows where coverage is thin. Security was not rescored.

Every finding has an impact level (`critical`, `high`, `medium` or `low`). Filter with `--min-impact <level>`; the [impact levels](https://loadwise.mintlify.app/configuration#impact-levels) section defines them.

## How fixes work

Review the diff before writing and run your tests afterwards. A plain `fix` previews automatic fixes for findings shown by default. To preview fixes for [hidden findings](https://loadwise.mintlify.app/false-positives#rules-hidden-by-default), use `--all-findings` or preview one fix with `--id FINDING_ID --dry-run`. Use `--rule` on its own to include findings hidden only by the default rule policy. Exclusions for tests, reviewed lines, saved verdicts and other reasons for doubt still apply. The following modes apply to the combined `fix` command.

| Command                                    | Eligible edits                                                                                               |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------ |
| `loadwise fix`                             | Preview automatic edits without writing.                                                                     |
| `loadwise fix --apply` or `--yes`          | Apply safe edits only. Leave unsafe (review-marked) findings untouched and count them in the output.         |
| `loadwise fix --all`                       | Also apply review-marked edits eligible for bulk application. Skip edits marked `requiresExplicitSelection`. |
| `loadwise fix --only perf --id FINDING_ID` | Approve the named edit individually, including one that requires explicit selection.                         |
| `loadwise fix --interactive`               | Review one diff at a time. Each review-marked edit needs its own `y`.                                        |
| `loadwise fix --all --dry-run`             | Preview bulk edits. Add `--dry-run` to `--apply` or `--id` to preview those modes too.                       |

- Add `--unsafe-fixes` to `--apply` to also apply unsafe edits eligible for bulk application, like `--all`; it honors `--only`, `--rule` and `--id`. Each fix is classified `safe` or `unsafe` in JSON as `fix.safety`.
- Findings without a generated edit are manual. `loadwise fix --handoff` prints them as a Markdown brief.
- Use the same directory, `--config`, `--workspace` and changed-line filters (`--uncommitted`, `--staged`, `--changed-since <ref>`) for the scan and the fix.
- `--patch` writes a Git patch without touching files. `--record-reversal` keeps a receipt that `--reverse <run-id>` can preview undoing; only a run recorded this way can be reversed. `--staged` fixes land in the working tree, so run `git add` on them. Prettier is loaded only from inside the project's Git repository, and the type check also refuses an edit that breaks an import or export in another file.
- To keep an intentional site, put `// loadwise-reviewed <rule-id> -- <reason>` on the line before it. Between JSX children use `{/* ... */}`, and in templates `<!-- ... -->`.

The [fixes guide](https://loadwise.mintlify.app/commands#fixes) covers recipes, `--json` output, formatting and the review rules in full.

## Editors

```sh
npx loadwise@latest editor setup
```

Setup installs the extension or prepares a language client for VS Code, VS Code Insiders, VSCodium, Grok Build (formerly Cursor), Devin (formerly Windsurf), Antigravity IDE, Trae, Qoder, Kiro, Positron, Zed, Sublime Text, Neovim, Helix, Emacs, Vim and JetBrains IDEs. Choose one with `--editor <name>`, or use `--editor stdio` for any other LSP client. A client can also launch `loadwise lsp --stdio` directly. Zed installs from the npm package (`loadwise editor setup --editor zed`). Diagnostics carry the rule as their code, with hovers, quick fixes, **Apply all** and dismissals. Requirements per editor are in the [editor guide](https://loadwise.mintlify.app/editor).

In Zed, automatic discovery of a project-local Loadwise CLI requires explicit opt-in. For a trusted project, set `LOADWISE_USE_PROJECT_CLI` to `"1"` in `lsp.loadwise.binary.env`.

## AI coding agents

Ask your agent to "Run Loadwise". A check stays read-only. The CLI gives recognized agents review instructions on stderr. By default, agents ask before fixing issues discovered during other work. An explicit fix request authorizes edits in scope. Use `npx loadwise agent init --mode auto` to let agents fix related issues as they work.

```sh
npm install --save-dev loadwise
npx loadwise agent init
```

`agent init` adds an after-edit hook and a local MCP server named `loadwise` for Claude Code, GitHub Copilot, Grok Build, Gemini CLI, Codex, Devin and Cline, plus a managed section in `AGENTS.md` imported from `CLAUDE.md`. After each edit, the hook runs the project's installed `loadwise` on that file with a 20-second limit and returns findings with their `--fix --only <id>` commands. The hook does nothing until Loadwise is installed. The earlier Claude Code plugin and its `/loadwise` command are removed; run `/plugin uninstall loadwise` if you installed the plugin.

- `loadwise agent init --hook block` (or `warn`, `off`) manages a Git pre-commit hook that runs `loadwise check --staged`.
- `agent init --tools <list>` configures tools whose folder does not exist yet, and `--global` writes the Cline MCP file in your home folder. `--no-edit-hooks` and `--no-mcp` skip those files, while `--edit-hooks off` and `--mcp off` remove only the Loadwise entries.
- `loadwise agent mcp --print-config` prints the stdio server entry for another MCP client.
- `loadwise agent instructions` prints the review workflow, `loadwise agent prompt` prints a prompt to paste into any agent, and `loadwise agent pending` lists saved handoff reports.
- `loadwise agent history` reads past fixes and review decisions. `loadwise agent verify` checks that every finding has a recorded outcome.
- `loadwise agent triage` lists findings that need a judgement call, with the code and the checks that decide whether to act; `loadwise agent forget` clears remembered false-positive verdicts, and `loadwise agent verdicts list|revoke|stats` lists, revokes or summarizes them.
- Detection uses agent environment variables. Set `LOADWISE_AGENT=1` to force it on and `LOADWISE_AGENT=0` to turn it off.

Hook files per tool, flags and known limits are in [AI coding agents](https://loadwise.mintlify.app/ai-agents).

## GitHub Action

The repository root is a composite action. It runs `loadwise check`, prints annotations on the pull request and uploads SARIF to code scanning.

```yaml
name: loadwise
on: pull_request
permissions:
  contents: read
  security-events: write
jobs:
  loadwise:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - uses: loadwise-dev/loadwise@v0
        with:
          changed-only: true
          fail-on: contract
```

Set `strict-coverage: true` to fail with exit code 2 and withhold SARIF when a selected checker returns no report or leaves selected files unchecked. A checker explicitly marked `not-applicable` counts as covered. The `coverage` output reports `complete` or `incomplete`.

Inputs are `checkers`, `path`, `scope`, `count-existing`, `strict-coverage`, `changed-only`, `base-sha`, `fail-on`, `upload-sarif`, `annotations`, `config`, `baseline`, `workspaces`, `skip`, `min-impact`, `ignore`, `include-contextual` and `online`. Defaults and details are in the [GitHub Action guide](https://loadwise.mintlify.app/github-action). Outside GitHub, `check --format` also writes `sarif`, `gitlab`, `junit`, `checkstyle`, `markdown` and `html` reports.

## Command reference

For programmatic checks, the [Node.js API](https://loadwise.mintlify.app/commands#nodejs-api) exports a typed `scan()` function. The example handles `complete`, `incomplete` and `invalid-input` results.

Run `loadwise <command> --help` for the options of each command. `loadwise` with no command runs `check`, and `loadwise --version` prints the installed version.

| Task                                  | Commands                                                                                                                              |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Scan a project or branch              | `loadwise check [directory]`, `loadwise check --uncommitted`, `loadwise check --changed-since origin/main`, `loadwise check --staged` |
| Understand a finding                  | `loadwise explain <rule-id>`                                                                                                          |
| Preview or apply edits                | `loadwise fix`, `loadwise fix --apply`, `loadwise fix --id <finding-id>`                                                              |
| Focus on one checker                  | `loadwise check --only perf` or `--skip maint`. Choose from `perf`, `rel`, `maint`, `sec` and `a11y`; full names also work.           |
| Review migrations or API changes      | `loadwise rel migrations`, `loadwise rel contracts`                                                                                   |
| Investigate slow database operations  | `loadwise perf db`, `loadwise perf plan <file>`, `loadwise perf traces <file>`                                                        |
| Check dependencies or other languages | `loadwise sec deps --online`, or `polyglot` under `loadwise perf`, `loadwise rel` or `loadwise sec`                                   |
| Inspect module dependencies           | `loadwise maint --graph <file>`                                                                                                       |
| Set up an editor                      | `loadwise editor setup`, `loadwise editor doctor`, `loadwise lsp --stdio`                                                             |
| Connect a coding agent                | `loadwise agent init`, `loadwise agent mcp --print-config`                                                                            |
| Report a false positive               | `loadwise report-fp --rule <rule-id>`                                                                                                 |
| Shell completion                      | `loadwise completion bash` (or `zsh`, `fish`, `powershell`)                                                                           |

`check` flags apply to every selected checker:

- `--json` prints one object with a key per selected checker (`performance`, `reliability`, `maintainability`, `security`, `accessibility`). `--format text|json|sarif|github|gitlab|junit|checkstyle|markdown|html|compact|grouped|editor` picks the combined report format. `compact` prints one line per finding, `grouped` groups findings by rule, and `html` writes an interactive standalone report. Add `--open` to save the HTML to a temp file and open it in your browser. The `editor` format supplies diagnostics for the extension-free workspace task. Use `--verbose` to disable automatic TTY summary truncation.
- `npx loadwise check --tui` opens the [interactive terminal](https://loadwise.mintlify.app/commands#interactive-terminal). Search with `/`, inspect a diff with Enter and press `?` for shortcuts. The `f` and `F` keys can edit files. Press `r` to rescan after edits.
- `--only <checkers>` and `--skip <checkers>` select checkers. `--config <file>` and `--workspace <name|path>` select configuration and packages.
- `--uncommitted`, `--staged` and `--changed-since <git-ref>` limit findings to changed lines; `--changed-since` compares with the merge base of the ref and `HEAD`. Choose one per run.
- `--concurrency <n|auto|off>` scans independent TypeScript programs in parallel (default `auto`).
- `--min-impact <level>` filters by impact. `--fail-on contract|all` sets the exit threshold. `--ignore <rule-id>` turns a rule off for one run. `--all-findings` (older name: `--include-contextual`) also shows lower-priority findings with their reasons.
- Performance, reliability and security use a strict default: they show only the rules that labelled sites from projects Loadwise was not tuned on admit, plus dependency advisories that match the exact locked version and secrets in a known provider token format or complete private keys outside example, demo and test paths. A `stream-pipe-unhandled-error` finding marked confirmed also shows, because a failed stream would crash the program. Some performance and reliability rules also show individual findings when the code demonstrates a specific behavior, such as copying the entire accumulated array on each append. Other findings remain contextual and never fail the run. Set a rule to `"warn"` or `"error"` to show it. A default `check` does not run the rules whose findings it would all hide; `--all-findings` does. See [Rules hidden by default](https://loadwise.mintlify.app/false-positives#rules-hidden-by-default).
- `loadwise check --confidence` emits JSON with `confidence`, `confidenceReason` and a suggested `verify` step. Use `--all-findings` to see uncertain cases too. The Node API accepts `scan({ confidence: true, includeContextual: true })`. A **confirmed** finding has direct evidence, such as a count over a limit or a database read keyed by the current loop item. **Likely** means a rule matched. **Possible** indicates a contextual finding. A confirmed finding can still be hidden by the default policy. These categories describe the evidence available to the checker. They do not predict a defect probability, guarantee a safe fix or change the exit status.
- `--write-baseline [file]` records current findings and `--baseline [file]` reports only new ones. The default file is `loadwise-baseline.json`.
- `loadwise baseline prune [--dry-run]` removes baseline entries that no longer match a finding.
- `--report-unused-dismissals` reports `// loadwise-reviewed` comments and entries in `.loadwise/dismissed.json` that no longer match a finding (full scan only).
- `--online` adds dependency advisory lookups. `--watch` rescans after saves. `--review` saves the report and prints an agent handoff.

When a broad root `jsconfig.json` includes sources covered by a workspace package's `tsconfig.json`, Loadwise checks those sources with the package's compiler options and still checks the files owned by the root project.

`fix` flags: `--apply` (alias `--yes`), `--interactive`, `--all`, `--dry-run`, `--id`, `--rule`, `--only`, `--handoff`, `--review`, `--json`, `--patch`, `--record-reversal`, `--reverse <run-id>`, `--polyglot-preview <sha256>`, `--recipe`, `--no-verify-types`, `--no-comments` and `--no-format`, plus the scope flags above.

**Exit codes** are `0` when no checker meets its exit threshold, `1` when a checker meets it, and `2` for invalid input, a configuration error or a failed or incomplete scan. Check `_coverage` in `check --json` even after exit `0`. A source checker skipped with reason `no-source-config` leaves the exit code unchanged. Scan notes go to stderr and `skippedFiles` lists files that left coverage incomplete.

**Configuration.** An optional `loadwise.config.json` sets defaults for every checker: selected checkers, ignored paths, rule levels, per-path overrides and checker policies. Add `"$schema": "./node_modules/loadwise/schema/loadwise.config.schema.json"` for editor completion. See the [configuration guide](https://loadwise.mintlify.app/configuration) and the [schema](https://github.com/loadwise-dev/loadwise/blob/main/schema/loadwise.config.schema.json). `--config` and `--ignore` override the file for one run.

**Memory and repeat checks.** The engine adjusts its garbage collector to the machine's memory. Set `GOMEMLIMIT`, for example `8GiB`, to give it a soft limit. Each `check` scans again by default. Set `LOADWISE_REPLAY=1` to let a local check reuse a recent result when its inputs are unchanged. Replay stays off in CI. See the [commands guide](https://loadwise.mintlify.app/commands) and [Troubleshooting](https://loadwise.mintlify.app/troubleshooting).

## Security and releases

Releases carry Sigstore attestations. [Release signatures](https://github.com/loadwise-dev/loadwise/blob/main/docs/release-signatures.md) shows how to verify a download with `gh attestation verify`. Report vulnerabilities as described in [SECURITY.md](https://github.com/loadwise-dev/loadwise/blob/main/SECURITY.md).

## Contributing

See [CONTRIBUTING.md](https://github.com/loadwise-dev/loadwise/blob/main/CONTRIBUTING.md) and the [contributing guide](https://loadwise.mintlify.app/contributing). After your first scan, [share a useful finding or a false positive](https://github.com/loadwise-dev/loadwise/issues/203), or [pick a good first issue](https://github.com/loadwise-dev/loadwise/issues?q=is%3Aissue%20is%3Aopen%20label%3A%22good%20first%20issue%22).

## Full Rule & Checker Reference

Browse offline with `loadwise explain --list` and `loadwise explain <rule-id>`. The CLI also lists `syntax-error`, a parser diagnostic excluded from the rule count below.

<details>
<summary><strong>Explore 488 rules across 5 checkers</strong></summary>

# Performance checker

`loadwise perf` finds repeated backend work and avoidable React, Vue and Angular rendering work in source code, OpenTelemetry traces and executed database plans. An **Impact:** line says which side is measured and which is estimated (`~`); a millisecond figure is never printed without a measurement behind it.

Sample text finding with its fix diff, from `loadwise perf examples/slow.ts --all-findings` (the rule is [hidden by default](https://loadwise.mintlify.app/false-positives#rules-hidden-by-default)):

```text
examples/slow.ts:6:50 [array-repeated-membership #b6e872450d12] medium: Each includes() can rescan this array, so many lookups cost quadratic time. Build `const lookup = new Set(values)` once outside the iteration and call `lookup.has(value)` if membership is stable.
  Fix (examples/slow.ts:6):
    - const visible = orders.filter(order => allowed.includes(order.customerId));
    + // Loadwise array-repeated-membership: A Set answers each membership test in
    + // constant time, where includes scanned the whole array.
    + const allowedSet = new Set(allowed);
    + const visible = orders.filter(order => allowedSet.has(order.customerId));
```

| Input                                   | Command after `npx loadwise perf`                                  | Needs a database                  |
| --------------------------------------- | ------------------------------------------------------------------ | --------------------------------- |
| JavaScript or TypeScript                | `-p tsconfig.json`, `--watch -p tsconfig.json` or `src/handler.ts` | No                                |
| Schema-aware index checks               | `--schema snapshot.json`                                           | No (snapshot)                     |
| Python, Go, Java, C#, Rust, Ruby, PHP   | `polyglot src`                                                     | No                                |
| OTLP/JSON from any application language | `traces request.otlp.json --threshold 5`                           | No                                |
| Executed PostgreSQL or MongoDB plan     | `plan explain.json`                                                | No                                |
| Live database inspection                | `db`                                                               | Yes, read-only unless `--measure` |

## Source checks

Run it where `tsconfig.json` or `jsconfig.json` lives, pass `-p path/to/config.json`, or give explicit JS/TS files. `--watch` rescans after saves. The `--engine js`, `--engine native` and `--native` options of earlier versions were [removed in 0.13](https://loadwise.mintlify.app/guides/upgrade-0.13#what-was-removed). Project discovery and the engine package are described in [Source checks](https://loadwise.mintlify.app/checkers/performance#source-checks).

<!-- loadwise:rules:start checker=performance group=source-checks -->

<a id="angular-default-change-detection"></a>[`angular-default-change-detection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-default-change-detection.md) · <a id="angular-missing-cleanup"></a>[`angular-missing-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-missing-cleanup.md) · <a id="angular-ngfor-missing-trackby"></a>[`angular-ngfor-missing-trackby`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-ngfor-missing-trackby.md) · <a id="angular-route-missing-title"></a>[`angular-route-missing-title`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-route-missing-title.md) · <a id="angular-subscribe-without-cleanup"></a>[`angular-subscribe-without-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-subscribe-without-cleanup.md) · <a id="angular-template-method-call"></a>[`angular-template-method-call`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-template-method-call.md) · <a id="angular-track-by-index"></a>[`angular-track-by-index`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/angular-track-by-index.md) · <a id="array-repeated-find"></a>[`array-repeated-find`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/array-repeated-find.md) · <a id="array-repeated-membership"></a>[`array-repeated-membership`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/array-repeated-membership.md) · <a id="array-shift-in-fifo-drain"></a>[`array-shift-in-fifo-drain`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/array-shift-in-fifo-drain.md) ·
<a id="dom-layout-thrashing"></a>[`dom-layout-thrashing`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/dom-layout-thrashing.md) · <a id="dom-listener-without-cleanup"></a>[`dom-listener-without-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/dom-listener-without-cleanup.md) · <a id="dom-unthrottled-scroll-resize"></a>[`dom-unthrottled-scroll-resize`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/dom-unthrottled-scroll-resize.md) ·
<a id="express-missing-compression"></a>[`express-missing-compression`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/express-missing-compression.md) · <a id="external-call-in-transaction"></a>[`external-call-in-transaction`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/external-call-in-transaction.md) ·
<a id="filter-for-existence"></a>[`filter-for-existence`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/filter-for-existence.md) · <a id="frontend-barrel-heavy-import"></a>[`frontend-barrel-heavy-import`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/frontend-barrel-heavy-import.md) · <a id="frontend-navigation-without-link"></a>[`frontend-navigation-without-link`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/frontend-navigation-without-link.md) · <a id="frontend-render-blocking-script"></a>[`frontend-render-blocking-script`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/frontend-render-blocking-script.md) ·
<a id="graphql-n-plus-one-resolver"></a>[`graphql-n-plus-one-resolver`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/graphql-n-plus-one-resolver.md) ·
<a id="heavy-media-in-request-handler"></a>[`heavy-media-in-request-handler`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/heavy-media-in-request-handler.md) ·
<a id="js-fixed-regexp-in-loop"></a>[`js-fixed-regexp-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/js-fixed-regexp-in-loop.md) · <a id="json-roundtrip-clone"></a>[`json-roundtrip-clone`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/json-roundtrip-clone.md) · <a id="json-stringify-in-loop"></a>[`json-stringify-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/json-stringify-in-loop.md) ·
<a id="list-count-per-request"></a>[`list-count-per-request`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/list-count-per-request.md) · <a id="list-query-overfetch"></a>[`list-query-overfetch`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/list-query-overfetch.md) · <a id="lit-missing-cleanup"></a>[`lit-missing-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/lit-missing-cleanup.md) · <a id="llm-call-without-max-tokens"></a>[`llm-call-without-max-tokens`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/llm-call-without-max-tokens.md) · <a id="loop-copy-accumulator"></a>[`loop-copy-accumulator`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/loop-copy-accumulator.md) ·
<a id="mikroorm-missing-identity-map-bypass"></a>[`mikroorm-missing-identity-map-bypass`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mikroorm-missing-identity-map-bypass.md) · <a id="mongoose-hydrate-for-to-object"></a>[`mongoose-hydrate-for-to-object`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mongoose-hydrate-for-to-object.md) · <a id="mongoose-missing-lean"></a>[`mongoose-missing-lean`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mongoose-missing-lean.md) ·
<a id="next-client-fetched-page-content"></a>[`next-client-fetched-page-content`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/next-client-fetched-page-content.md) · <a id="next-missing-route-metadata"></a>[`next-missing-route-metadata`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/next-missing-route-metadata.md) · <a id="next-sitewide-noindex"></a>[`next-sitewide-noindex`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/next-sitewide-noindex.md) · <a id="node-event-listener-leak"></a>[`node-event-listener-leak`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/node-event-listener-leak.md) · <a id="node-sync-compression-in-async"></a>[`node-sync-compression-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/node-sync-compression-in-async.md) · <a id="node-sync-crypto-in-async"></a>[`node-sync-crypto-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/node-sync-crypto-in-async.md) · <a id="node-sync-fs-in-async"></a>[`node-sync-fs-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/node-sync-fs-in-async.md) · <a id="node-sync-process-in-async"></a>[`node-sync-process-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/node-sync-process-in-async.md) · <a id="notification-send-in-loop"></a>[`notification-send-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/notification-send-in-loop.md) · <a id="nuxt-client-fetched-page-content"></a>[`nuxt-client-fetched-page-content`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/nuxt-client-fetched-page-content.md) · <a id="nuxt-missing-route-metadata"></a>[`nuxt-missing-route-metadata`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/nuxt-missing-route-metadata.md) · <a id="nuxt-sitewide-noindex"></a>[`nuxt-sitewide-noindex`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/nuxt-sitewide-noindex.md) ·
<a id="orm-cartesian-include"></a>[`orm-cartesian-include`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-cartesian-include.md) · <a id="orm-deep-offset"></a>[`orm-deep-offset`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-deep-offset.md) ·
<a id="password-hash-pure-js"></a>[`password-hash-pure-js`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/password-hash-pure-js.md) · <a id="password-hash-sync-in-async"></a>[`password-hash-sync-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/password-hash-sync-in-async.md) · <a id="pg-count-materialization"></a>[`pg-count-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-count-materialization.md) · <a id="pg-filter-materialization"></a>[`pg-filter-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-filter-materialization.md) · <a id="pg-first-materialization"></a>[`pg-first-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-first-materialization.md) · <a id="pg-query-in-loop"></a>[`pg-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-query-in-loop.md) · <a id="pg-top-k-materialization"></a>[`pg-top-k-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-top-k-materialization.md) · <a id="pg-unreleased-checkout"></a>[`pg-unreleased-checkout`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-unreleased-checkout.md) · <a id="pool-created-per-request-or-item"></a>[`pool-created-per-request-or-item`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pool-created-per-request-or-item.md) · <a id="prisma-count-materialization"></a>[`prisma-count-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-count-materialization.md) · <a id="prisma-filter-materialization"></a>[`prisma-filter-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-filter-materialization.md) · <a id="prisma-first-materialization"></a>[`prisma-first-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-first-materialization.md) · <a id="prisma-query-in-loop"></a>[`prisma-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-query-in-loop.md) · <a id="prisma-top-k-materialization"></a>[`prisma-top-k-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-top-k-materialization.md) · <a id="prisma-wide-projection"></a>[`prisma-wide-projection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-wide-projection.md) ·
<a id="queue-add-in-loop"></a>[`queue-add-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/queue-add-in-loop.md) ·
<a id="react-component-defined-in-component"></a>[`react-component-defined-in-component`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-component-defined-in-component.md) · <a id="react-context-value-recreated"></a>[`react-context-value-recreated`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-context-value-recreated.md) · <a id="react-fetch-in-effect-no-abort"></a>[`react-fetch-in-effect-no-abort`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-fetch-in-effect-no-abort.md) · <a id="react-index-as-key"></a>[`react-index-as-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-index-as-key.md) · <a id="react-inline-object-in-jsx-prop"></a>[`react-inline-object-in-jsx-prop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-inline-object-in-jsx-prop.md) · <a id="react-missing-cleanup"></a>[`react-missing-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-missing-cleanup.md) · <a id="react-unthrottled-input-fetch"></a>[`react-unthrottled-input-fetch`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/react-unthrottled-input-fetch.md) · <a id="rebuild-lookup-in-loop"></a>[`rebuild-lookup-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/rebuild-lookup-in-loop.md) · <a id="redis-command-in-loop"></a>[`redis-command-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/redis-command-in-loop.md) · <a id="redis-keys-command"></a>[`redis-keys-command`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/redis-keys-command.md) · <a id="reduce-copy-accumulator"></a>[`reduce-copy-accumulator`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/reduce-copy-accumulator.md) ·
<a id="sequelize-missing-raw"></a>[`sequelize-missing-raw`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/sequelize-missing-raw.md) · <a id="sequential-http-in-loop"></a>[`sequential-http-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/sequential-http-in-loop.md) · <a id="serial-awaits-in-literal"></a>[`serial-awaits-in-literal`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/serial-awaits-in-literal.md) · <a id="service-query-in-loop"></a>[`service-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/service-query-in-loop.md) · <a id="session-memory-store"></a>[`session-memory-store`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/session-memory-store.md) · <a id="solid-missing-cleanup"></a>[`solid-missing-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/solid-missing-cleanup.md) · <a id="sql-select-star-in-query"></a>[`sql-select-star-in-query`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/sql-select-star-in-query.md) · <a id="svelte-client-fetched-page-content"></a>[`svelte-client-fetched-page-content`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/svelte-client-fetched-page-content.md) · <a id="svelte-each-missing-key"></a>[`svelte-each-missing-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/svelte-each-missing-key.md) · <a id="svelte-index-as-key"></a>[`svelte-index-as-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/svelte-index-as-key.md) · <a id="svelte-missing-cleanup"></a>[`svelte-missing-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/svelte-missing-cleanup.md) · <a id="svelte-missing-route-metadata"></a>[`svelte-missing-route-metadata`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/svelte-missing-route-metadata.md) ·
<a id="unbounded-list-query"></a>[`unbounded-list-query`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/unbounded-list-query.md) · <a id="unbounded-module-cache"></a>[`unbounded-module-cache`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/unbounded-module-cache.md) ·
<a id="vue-index-as-key"></a>[`vue-index-as-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/vue-index-as-key.md) · <a id="vue-v-for-missing-key"></a>[`vue-v-for-missing-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/vue-v-for-missing-key.md) · <a id="vue-v-if-with-v-for"></a>[`vue-v-if-with-v-for`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/vue-v-if-with-v-for.md) · <a id="vue-watch-missing-cleanup"></a>[`vue-watch-missing-cleanup`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/vue-watch-missing-cleanup.md) ·
<a id="whole-payload-in-memory"></a>[`whole-payload-in-memory`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/whole-payload-in-memory.md)

<!-- loadwise:rules:end -->

## ORM and query integrity checks

Loadwise checks Prisma Client (`@prisma/client`), selected Prisma 8 SQL APIs, Drizzle ORM (PostgreSQL, MySQL and SQLite core APIs), TypeORM, Sequelize, Mongoose, Knex, Kysely and node-postgres. Building an array of lazy Prisma queries alone is quiet, and same-tick `findUnique` calls that Prisma Client batches itself are left to runtime traces.

[Prisma 8 checks](https://loadwise.mintlify.app/guides/prisma-typeorm-drizzle#prisma-8) cover selected query, transaction and client creation patterns. PostgreSQL has a Prisma 8.0.1 test project. SQLite, MySQL and MariaDB have typed samples only, using `8.0.1-ea.0`. Loadwise reports a coverage note for Prisma 8 MongoDB queries.

<!-- loadwise:rules:start checker=performance group=orm-and-query-integrity-checks -->

<a id="drizzle-query-in-loop"></a>[`drizzle-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/drizzle-query-in-loop.md) ·
<a id="guard-query-per-request"></a>[`guard-query-per-request`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/guard-query-per-request.md) ·
<a id="orm-count-for-existence"></a>[`orm-count-for-existence`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-count-for-existence.md) · <a id="orm-count-materialization"></a>[`orm-count-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-count-materialization.md) · <a id="orm-filter-materialization"></a>[`orm-filter-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-filter-materialization.md) · <a id="orm-first-materialization"></a>[`orm-first-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-first-materialization.md) · <a id="orm-load-then-save"></a>[`orm-load-then-save`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-load-then-save.md) · <a id="orm-query-in-loop"></a>[`orm-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-query-in-loop.md) · <a id="orm-top-k-materialization"></a>[`orm-top-k-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-top-k-materialization.md) · <a id="orm-transaction-in-loop"></a>[`orm-transaction-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-transaction-in-loop.md) ·
<a id="prisma-distinct-in-memory"></a>[`prisma-distinct-in-memory`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-distinct-in-memory.md) · <a id="prisma-relation-count-in-list"></a>[`prisma-relation-count-in-list`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-relation-count-in-list.md) ·
<a id="typeorm-existence-materialization"></a>[`typeorm-existence-materialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/typeorm-existence-materialization.md) · <a id="typeorm-load-then-save"></a>[`typeorm-load-then-save`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/typeorm-load-then-save.md) · <a id="typeorm-transaction-in-loop"></a>[`typeorm-transaction-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/typeorm-transaction-in-loop.md) · <a id="typeorm-wide-projection"></a>[`typeorm-wide-projection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/typeorm-wide-projection.md)

<!-- loadwise:rules:end -->

### Project-defined access policy

Put a policy in the `performance` section of `loadwise.config.json`, or pass `--policy path/to/file.json`. The [access policy guide](https://loadwise.mintlify.app/checkers/performance#project-defined-access-policy) lists its sections, and [examples/query-policy.json](https://github.com/loadwise-dev/loadwise/blob/main/examples/query-policy.json) is a starting point.

### Async work and sorting

<!-- loadwise:rules:start checker=performance group=async-work-and-sorting -->

<a id="await-before-early-exit"></a>[`await-before-early-exit`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/await-before-early-exit.md) ·
<a id="count-then-page-serial"></a>[`count-then-page-serial`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/count-then-page-serial.md) ·
<a id="drizzle-last-insert-id"></a>[`drizzle-last-insert-id`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/drizzle-last-insert-id.md) ·
<a id="known-reads-awaited-serially"></a>[`known-reads-awaited-serially`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/known-reads-awaited-serially.md) ·
<a id="next-server-fetch-waterfall"></a>[`next-server-fetch-waterfall`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/next-server-fetch-waterfall.md) · <a id="numeric-sort-for-extreme"></a>[`numeric-sort-for-extreme`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/numeric-sort-for-extreme.md) · <a id="nuxt-fetch-waterfall"></a>[`nuxt-fetch-waterfall`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/nuxt-fetch-waterfall.md) ·
<a id="orm-unused-count"></a>[`orm-unused-count`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/orm-unused-count.md) ·
<a id="prisma-count-for-existence"></a>[`prisma-count-for-existence`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/prisma-count-for-existence.md) · <a id="promise-combinator-serial-await"></a>[`promise-combinator-serial-await`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/promise-combinator-serial-await.md) ·
<a id="repeated-workbook-decode"></a>[`repeated-workbook-decode`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/repeated-workbook-decode.md) ·
<a id="svelte-load-fetch-waterfall"></a>[`svelte-load-fetch-waterfall`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/svelte-load-fetch-waterfall.md) ·
<a id="typeorm-unused-count"></a>[`typeorm-unused-count`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/typeorm-unused-count.md)

<!-- loadwise:rules:end -->

## Schema-aware index checks

The source checker compares the indexes declared in the project's ORM schema (Prisma, Drizzle, TypeORM, Sequelize, Mongoose) with the queries it finds. Pass `--schema snapshot.json` (written by `perf db --schema-snapshot`) to use real table sizes. Details are in [Schema-aware index checks](https://loadwise.mintlify.app/checkers/performance#schema-aware-index-checks).

<!-- loadwise:rules:start checker=performance group=schema-aware-index-checks -->

<a id="index-missing-filter"></a>[`index-missing-filter`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/index-missing-filter.md) · <a id="index-missing-foreign-key"></a>[`index-missing-foreign-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/index-missing-foreign-key.md) · <a id="index-missing-order"></a>[`index-missing-order`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/index-missing-order.md) · <a id="index-redundant-prefix"></a>[`index-redundant-prefix`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/index-redundant-prefix.md) · <a id="index-unusable-expression"></a>[`index-unusable-expression`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/index-unusable-expression.md) · <a id="index-unusable-pattern"></a>[`index-unusable-pattern`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/index-unusable-pattern.md)

<!-- loadwise:rules:end -->

## Polyglot source checks

`npx loadwise perf polyglot src` checks Python, Go, Java, C#, Rust, Ruby and PHP files with the optional [ast-grep](https://ast-grep.github.io/) binary, and `npx loadwise rel polyglot src` runs the reliability patterns. Details are in [Polyglot source checks](https://loadwise.mintlify.app/checkers/performance#polyglot-source-checks).

<!-- loadwise:rules:start checker=performance group=polyglot-source-checks -->

<a id="csharp-ef-count-materialized"></a>[`csharp-ef-count-materialized`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/csharp-ef-count-materialized.md) · <a id="csharp-ef-query-in-loop"></a>[`csharp-ef-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/csharp-ef-query-in-loop.md) · <a id="csharp-fixed-regex-in-loop"></a>[`csharp-fixed-regex-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/csharp-fixed-regex-in-loop.md) · <a id="csharp-string-concat-in-loop"></a>[`csharp-string-concat-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/csharp-string-concat-in-loop.md) ·
<a id="go-fixed-regexp-in-loop"></a>[`go-fixed-regexp-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/go-fixed-regexp-in-loop.md) · <a id="go-sql-query-in-loop"></a>[`go-sql-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/go-sql-query-in-loop.md) · <a id="go-string-concat-in-loop"></a>[`go-string-concat-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/go-string-concat-in-loop.md) ·
<a id="java-fixed-regex-in-loop"></a>[`java-fixed-regex-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/java-fixed-regex-in-loop.md) · <a id="java-jdbc-query-in-loop"></a>[`java-jdbc-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/java-jdbc-query-in-loop.md) · <a id="java-string-concat-in-loop"></a>[`java-string-concat-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/java-string-concat-in-loop.md) ·
<a id="php-eloquent-query-in-loop"></a>[`php-eloquent-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/php-eloquent-query-in-loop.md) · <a id="python-blocking-sleep-in-async"></a>[`python-blocking-sleep-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/python-blocking-sleep-in-async.md) · <a id="python-copy-growing-list"></a>[`python-copy-growing-list`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/python-copy-growing-list.md) · <a id="python-fixed-regex-in-loop"></a>[`python-fixed-regex-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/python-fixed-regex-in-loop.md) · <a id="python-n-plus-one-orm-loop"></a>[`python-n-plus-one-orm-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/python-n-plus-one-orm-loop.md) · <a id="python-sync-requests-in-async"></a>[`python-sync-requests-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/python-sync-requests-in-async.md) · <a id="python-unbounded-comprehension"></a>[`python-unbounded-comprehension`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/python-unbounded-comprehension.md) ·
<a id="ruby-active-record-query-in-loop"></a>[`ruby-active-record-query-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/ruby-active-record-query-in-loop.md) · <a id="rust-clone-in-loop"></a>[`rust-clone-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/rust-clone-in-loop.md) · <a id="rust-fixed-regex-in-loop"></a>[`rust-fixed-regex-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/rust-fixed-regex-in-loop.md) · <a id="rust-format-in-loop"></a>[`rust-format-in-loop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/rust-format-in-loop.md)

<!-- loadwise:rules:end -->

## Trace checks in other languages and databases

`npx loadwise perf traces <file>` reads one local OTLP, Jaeger or Zipkin v2 JSON export, and `--threshold` sets how many similar sibling calls form a finding. It refuses files over 128 MiB and binary OTLP protobuf (export JSON instead). Details are in [Trace checks](https://loadwise.mintlify.app/checkers/performance#trace-checks-in-other-languages-and-databases).

<!-- loadwise:rules:start checker=performance group=trace-checks-in-other-languages-and-databases -->

<a id="duplicate-key-read"></a>[`duplicate-key-read`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/duplicate-key-read.md) ·
<a id="redis-keys-scan"></a>[`redis-keys-scan`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/redis-keys-scan.md) · <a id="redis-repeated-read"></a>[`redis-repeated-read`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/redis-repeated-read.md) · <a id="repeated-db-span"></a>[`repeated-db-span`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/repeated-db-span.md)

<!-- loadwise:rules:end -->

## Executed query plans

`npx loadwise perf plan <file>` reads PostgreSQL `EXPLAIN (ANALYZE, FORMAT JSON)` or MongoDB `explain("executionStats")` output and reports the stage path and observed counts. It also refuses files over 128 MiB. Details are in [Executed query plans](https://loadwise.mintlify.app/checkers/performance#executed-query-plans).

<!-- loadwise:rules:start checker=performance group=executed-query-plans -->

<a id="mongo-collection-scan"></a>[`mongo-collection-scan`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mongo-collection-scan.md) · <a id="mongo-deep-skip"></a>[`mongo-deep-skip`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mongo-deep-skip.md) · <a id="mongo-disk-sort"></a>[`mongo-disk-sort`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mongo-disk-sort.md) ·
<a id="pg-deep-offset"></a>[`pg-deep-offset`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-deep-offset.md) · <a id="pg-disk-sort"></a>[`pg-disk-sort`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-disk-sort.md) · <a id="pg-sequential-scan"></a>[`pg-sequential-scan`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/pg-sequential-scan.md)

<!-- loadwise:rules:end -->

## Database inspection (optional)

`npx loadwise perf db` is the only command that connects to a database. Point it at a staging or read replica database, never a primary you cannot afford to touch. It uses the project's own `pg`, `mysql2` or `mongodb` package.

For a server connection, set `DATABASE_URL` (or the variable named by `--url-env`) or the `DB_*` variables. To read them from a file, pass `--env-file FILE` on each database command.

```sh
npx loadwise perf db --env-file .env.staging --schema-snapshot snapshot.json
npx loadwise perf db --env-file .env.staging --queries queries.sql --analyze
npx loadwise perf --schema snapshot.json
```

<!-- loadwise:rules:start checker=performance group=database-inspection-optional -->

<a id="db-duplicate-index"></a>[`db-duplicate-index`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-duplicate-index.md) · <a id="db-missing-index"></a>[`db-missing-index`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-missing-index.md) · <a id="db-seq-scan-heavy-table"></a>[`db-seq-scan-heavy-table`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-seq-scan-heavy-table.md) · <a id="db-slow-query-plan"></a>[`db-slow-query-plan`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-slow-query-plan.md) · <a id="db-sqlite-large-scan"></a>[`db-sqlite-large-scan`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-sqlite-large-scan.md) · <a id="db-unindexed-foreign-key"></a>[`db-unindexed-foreign-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-unindexed-foreign-key.md) · <a id="db-unused-index"></a>[`db-unused-index`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/db-unused-index.md) ·
<a id="mongo-collection-scan-observed"></a>[`mongo-collection-scan-observed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/performance/mongo-collection-scan-observed.md)

<!-- loadwise:rules:end -->

Database inspection is read-only by default. Use `--measure --i-understand-this-locks-tables` only on a PostgreSQL staging database. It builds each suggested index in a read-write transaction and blocks writes to the table until the timing tests finish and the transaction rolls back. The [database inspection guide](https://loadwise.mintlify.app/checkers/performance#database-inspection-optional) covers every flag (`--top`, `--queries`, `--analyze`, `--runs`), SQLite files, MySQL without TLS and the safety limits.

# Reliability checker

`loadwise rel` finds code that fails at runtime or under concurrency: unhandled rejections, swallowed errors, races, missing timeouts and idempotency, transactions that escape their client, unsafe migrations and breaking API changes. It shares the source check of `loadwise perf`, so project discovery, policy, config, baselines and fix flags are the same, and `loadwise check` type-checks the project once for both. Run it with `npx loadwise rel -p tsconfig.json`; `npx loadwise rel --help` lists every flag. `loadwise rel --fail-on contract` enforces only `pg-transaction-on-pool`.

## Source rules

Some rules moved here from the performance and maintainability checkers and kept their ids, so existing `// loadwise-reviewed` comments, `--ignore` flags and config `rules` entries keep working. `csharp-async-void` and the `python-`, `go-`, `java-`, `csharp-`, `kotlin-` and `rust-` rules come from `loadwise rel polyglot`, which needs the optional ast-grep executable.

<!-- loadwise:rules:start checker=reliability group=source-rules -->

<a id="angular-async-effect-callback"></a>[`angular-async-effect-callback`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/angular-async-effect-callback.md) · <a id="angular-signal-mutated-in-place"></a>[`angular-signal-mutated-in-place`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/angular-signal-mutated-in-place.md) · <a id="assignment-in-condition"></a>[`assignment-in-condition`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/assignment-in-condition.md) · <a id="async-array-predicate"></a>[`async-array-predicate`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/async-array-predicate.md) · <a id="async-callback-unhandled-rejection"></a>[`async-callback-unhandled-rejection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/async-callback-unhandled-rejection.md) · <a id="async-promise-executor"></a>[`async-promise-executor`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/async-promise-executor.md) · <a id="async-route-unhandled-rejection"></a>[`async-route-unhandled-rejection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/async-route-unhandled-rejection.md) ·
<a id="browser-not-closed"></a>[`browser-not-closed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/browser-not-closed.md) ·
<a id="check-then-update-race"></a>[`check-then-update-race`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/check-then-update-race.md) · <a id="child-process-without-error-listener"></a>[`child-process-without-error-listener`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/child-process-without-error-listener.md) · <a id="crlf-unsafe-line-split"></a>[`crlf-unsafe-line-split`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/crlf-unsafe-line-split.md) · <a id="csharp-async-void"></a>[`csharp-async-void`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/csharp-async-void.md) · <a id="csharp-disposable-without-using"></a>[`csharp-disposable-without-using`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/csharp-disposable-without-using.md) · <a id="csharp-sync-task-wait-in-async"></a>[`csharp-sync-task-wait-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/csharp-sync-task-wait-in-async.md) ·
<a id="db-pool-client-not-released"></a>[`db-pool-client-not-released`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/db-pool-client-not-released.md) · <a id="discarded-error-result"></a>[`discarded-error-result`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/discarded-error-result.md) · <a id="discarded-file-write-count"></a>[`discarded-file-write-count`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/discarded-file-write-count.md) · <a id="drizzle-unfiltered-write"></a>[`drizzle-unfiltered-write`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/drizzle-unfiltered-write.md) · <a id="drizzle-write-preflight"></a>[`drizzle-write-preflight`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/drizzle-write-preflight.md) ·
<a id="error-logged-without-stack"></a>[`error-logged-without-stack`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/error-logged-without-stack.md) · <a id="error-rethrown-without-cause"></a>[`error-rethrown-without-cause`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/error-rethrown-without-cause.md) · <a id="expo-env-missing-prefix"></a>[`expo-env-missing-prefix`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/expo-env-missing-prefix.md) ·
<a id="file-handle-not-closed"></a>[`file-handle-not-closed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/file-handle-not-closed.md) · <a id="find-then-create-race"></a>[`find-then-create-race`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/find-then-create-race.md) · <a id="floating-promise"></a>[`floating-promise`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/floating-promise.md) ·
<a id="go-defer-before-error-check"></a>[`go-defer-before-error-check`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/go-defer-before-error-check.md) · <a id="go-error-discarded"></a>[`go-error-discarded`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/go-error-discarded.md) · <a id="go-http-call-without-deadline"></a>[`go-http-call-without-deadline`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/go-http-call-without-deadline.md) · <a id="go-http-response-body-not-closed"></a>[`go-http-response-body-not-closed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/go-http-response-body-not-closed.md) · <a id="go-sql-rows-leaked"></a>[`go-sql-rows-leaked`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/go-sql-rows-leaked.md) · <a id="go-sql-rows-unchecked-err"></a>[`go-sql-rows-unchecked-err`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/go-sql-rows-unchecked-err.md) ·
<a id="http-call-without-timeout"></a>[`http-call-without-timeout`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/http-call-without-timeout.md) ·
<a id="interval-not-cleared"></a>[`interval-not-cleared`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/interval-not-cleared.md) · <a id="invalid-typeof-comparison"></a>[`invalid-typeof-comparison`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/invalid-typeof-comparison.md) ·
<a id="java-resource-without-try"></a>[`java-resource-without-try`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/java-resource-without-try.md) · <a id="java-shared-date-format"></a>[`java-shared-date-format`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/java-shared-date-format.md) · <a id="json-parse-unguarded"></a>[`json-parse-unguarded`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/json-parse-unguarded.md) ·
<a id="kotlin-run-blocking-in-suspend"></a>[`kotlin-run-blocking-in-suspend`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/kotlin-run-blocking-in-suspend.md) ·
<a id="lit-state-mutated-in-place"></a>[`lit-state-mutated-in-place`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/lit-state-mutated-in-place.md) · <a id="loop-index-past-length"></a>[`loop-index-past-length`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/loop-index-past-length.md) · <a id="lossy-same-file-text-rewrite"></a>[`lossy-same-file-text-rewrite`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/lossy-same-file-text-rewrite.md) ·
<a id="mongodb-uncast-id"></a>[`mongodb-uncast-id`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/mongodb-uncast-id.md) · <a id="mongoose-aggregate-uncast-id"></a>[`mongoose-aggregate-uncast-id`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/mongoose-aggregate-uncast-id.md) · <a id="mysql-last-insert-id-on-pool"></a>[`mysql-last-insert-id-on-pool`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/mysql-last-insert-id-on-pool.md) · <a id="mysql-session-on-pool"></a>[`mysql-session-on-pool`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/mysql-session-on-pool.md) ·
<a id="nan-comparison"></a>[`nan-comparison`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/nan-comparison.md) · <a id="next-server-env-in-client"></a>[`next-server-env-in-client`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/next-server-env-in-client.md) · <a id="numeric-array-default-sort"></a>[`numeric-array-default-sort`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/numeric-array-default-sort.md) ·
<a id="orm-transaction-client-escape"></a>[`orm-transaction-client-escape`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/orm-transaction-client-escape.md) · <a id="orm-unfiltered-write"></a>[`orm-unfiltered-write`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/orm-unfiltered-write.md) ·
<a id="parse-failure-resets-file"></a>[`parse-failure-resets-file`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/parse-failure-resets-file.md) · <a id="payment-missing-idempotency-key"></a>[`payment-missing-idempotency-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/payment-missing-idempotency-key.md) · <a id="pg-advisory-lock-session"></a>[`pg-advisory-lock-session`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/pg-advisory-lock-session.md) · <a id="pg-listen-session"></a>[`pg-listen-session`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/pg-listen-session.md) · <a id="pg-transaction-on-pool"></a>[`pg-transaction-on-pool`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/pg-transaction-on-pool.md) · <a id="pool-without-connection-timeout"></a>[`pool-without-connection-timeout`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/pool-without-connection-timeout.md) · <a id="prisma-dependent-writes"></a>[`prisma-dependent-writes`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/prisma-dependent-writes.md) · <a id="prisma-read-modify-write"></a>[`prisma-read-modify-write`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/prisma-read-modify-write.md) · <a id="prisma-transaction-client-escape"></a>[`prisma-transaction-client-escape`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/prisma-transaction-client-escape.md) · <a id="promise-return-escapes-catch"></a>[`promise-return-escapes-catch`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/promise-return-escapes-catch.md) · <a id="python-bare-except"></a>[`python-bare-except`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/python-bare-except.md) · <a id="python-file-not-closed"></a>[`python-file-not-closed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/python-file-not-closed.md) · <a id="python-mutated-mutable-default"></a>[`python-mutated-mutable-default`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/python-mutated-mutable-default.md) · <a id="python-requests-without-timeout"></a>[`python-requests-without-timeout`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/python-requests-without-timeout.md) · <a id="python-swallowed-exception"></a>[`python-swallowed-exception`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/python-swallowed-exception.md) ·
<a id="query-runner-not-released"></a>[`query-runner-not-released`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/query-runner-not-released.md) ·
<a id="react-async-effect-callback"></a>[`react-async-effect-callback`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/react-async-effect-callback.md) · <a id="react-effect-sets-state-every-render"></a>[`react-effect-sets-state-every-render`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/react-effect-sets-state-every-render.md) · <a id="react-list-missing-key"></a>[`react-list-missing-key`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/react-list-missing-key.md) · <a id="react-state-mutated-in-place"></a>[`react-state-mutated-in-place`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/react-state-mutated-in-place.md) · <a id="redis-incr-then-expire"></a>[`redis-incr-then-expire`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/redis-incr-then-expire.md) · <a id="request-number-unvalidated"></a>[`request-number-unvalidated`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/request-number-unvalidated.md) · <a id="retry-without-backoff"></a>[`retry-without-backoff`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/retry-without-backoff.md) · <a id="return-in-finally"></a>[`return-in-finally`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/return-in-finally.md) · <a id="return-newline"></a>[`return-newline`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/return-newline.md) · <a id="rust-blocking-std-in-async"></a>[`rust-blocking-std-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/rust-blocking-std-in-async.md) · <a id="rust-mutex-guard-across-await"></a>[`rust-mutex-guard-across-await`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/rust-mutex-guard-across-await.md) · <a id="rust-unwrap-in-production"></a>[`rust-unwrap-in-production`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/rust-unwrap-in-production.md) ·
<a id="same-file-stream-truncation"></a>[`same-file-stream-truncation`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/same-file-stream-truncation.md) · <a id="solid-async-effect-callback"></a>[`solid-async-effect-callback`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/solid-async-effect-callback.md) · <a id="solid-effect-writes-read-signal"></a>[`solid-effect-writes-read-signal`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/solid-effect-writes-read-signal.md) · <a id="solid-signal-mutated-in-place"></a>[`solid-signal-mutated-in-place`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/solid-signal-mutated-in-place.md) · <a id="sql-insert-truncated-at-semicolon"></a>[`sql-insert-truncated-at-semicolon`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/sql-insert-truncated-at-semicolon.md) · <a id="stream-pipe-unhandled-error"></a>[`stream-pipe-unhandled-error`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/stream-pipe-unhandled-error.md) · <a id="svelte-async-effect-callback"></a>[`svelte-async-effect-callback`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/svelte-async-effect-callback.md) · <a id="swallowed-error"></a>[`swallowed-error`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/swallowed-error.md) · <a id="switch-not-exhaustive"></a>[`switch-not-exhaustive`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/switch-not-exhaustive.md) ·
<a id="test-cleanup-after-await"></a>[`test-cleanup-after-await`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/test-cleanup-after-await.md) · <a id="throw-non-error"></a>[`throw-non-error`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/throw-non-error.md) · <a id="typeorm-transaction-client-escape"></a>[`typeorm-transaction-client-escape`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/typeorm-transaction-client-escape.md) ·
<a id="unbounded-promise-all"></a>[`unbounded-promise-all`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/unbounded-promise-all.md) · <a id="uncaught-exception-continues"></a>[`uncaught-exception-continues`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/uncaught-exception-continues.md) · <a id="unchecked-json-cast"></a>[`unchecked-json-cast`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/unchecked-json-cast.md) · <a id="unguarded-boundary-access"></a>[`unguarded-boundary-access`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/unguarded-boundary-access.md) · <a id="unreachable-code"></a>[`unreachable-code`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/unreachable-code.md) · <a id="upload-without-size-limit"></a>[`upload-without-size-limit`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/upload-without-size-limit.md) ·
<a id="vite-env-missing-prefix"></a>[`vite-env-missing-prefix`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/vite-env-missing-prefix.md) · <a id="vue-async-effect-callback"></a>[`vue-async-effect-callback`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/vue-async-effect-callback.md) ·
<a id="webhook-missing-idempotency-check"></a>[`webhook-missing-idempotency-check`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/webhook-missing-idempotency-check.md)

<!-- loadwise:rules:end -->

## Migration safety

`npx loadwise rel migrations` reads Prisma, Drizzle, TypeORM, Knex and Sequelize migrations (SQL or code) and flags potentially unsafe schema changes. It reads files only. `--dialect postgres|mysql|sqlite|sqlserver` selects the rule set, `--json` gives structured output, and `--ignore RULE` skips a rule. The older `loadwise perf migrations` and `loadwise perf contracts` still work and print a note pointing to `rel`.

SQLite rebuilds, SQL Server index builds, dialect discovery and which migration files are read are covered in [Migration safety](https://loadwise.mintlify.app/checkers/reliability#migration-safety).

<!-- loadwise:rules:start checker=reliability group=migration-safety -->

<a id="migration-breaking-drop"></a>[`migration-breaking-drop`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-breaking-drop.md) · <a id="migration-breaking-rename"></a>[`migration-breaking-rename`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-breaking-rename.md) · <a id="migration-column-type-rewrite"></a>[`migration-column-type-rewrite`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-column-type-rewrite.md) · <a id="migration-concurrent-in-transaction"></a>[`migration-concurrent-in-transaction`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-concurrent-in-transaction.md) · <a id="migration-constraint-not-valid"></a>[`migration-constraint-not-valid`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-constraint-not-valid.md) · <a id="migration-constraint-without-index"></a>[`migration-constraint-without-index`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-constraint-without-index.md) · <a id="migration-index-not-concurrent"></a>[`migration-index-not-concurrent`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-index-not-concurrent.md) · <a id="migration-missing-lock-timeout"></a>[`migration-missing-lock-timeout`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-missing-lock-timeout.md) · <a id="migration-mysql-lock-unspecified"></a>[`migration-mysql-lock-unspecified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-mysql-lock-unspecified.md) · <a id="migration-mysql-table-copy"></a>[`migration-mysql-table-copy`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-mysql-table-copy.md) · <a id="migration-not-null-without-default"></a>[`migration-not-null-without-default`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-not-null-without-default.md) · <a id="migration-set-not-null-scan"></a>[`migration-set-not-null-scan`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-set-not-null-scan.md) · <a id="migration-sqlserver-offline-index"></a>[`migration-sqlserver-offline-index`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-sqlserver-offline-index.md) · <a id="migration-table-access-exclusive-lock"></a>[`migration-table-access-exclusive-lock`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-table-access-exclusive-lock.md) · <a id="migration-table-rewrite-command"></a>[`migration-table-rewrite-command`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-table-rewrite-command.md) · <a id="migration-unparsed"></a>[`migration-unparsed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-unparsed.md) · <a id="migration-volatile-default"></a>[`migration-volatile-default`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/migration-volatile-default.md)

<!-- loadwise:rules:end -->

Only new migrations fail the run; older ones are contextual (counted, listed with `--all-findings`, never exit 1). In CI, `--changed-since origin/main` enforces only migrations the branch adds or changes (plus untracked files) and needs a full-history checkout (`fetch-depth: 0`). For a project with existing migrations, accept them once:

```sh
npx loadwise rel migrations --write-baseline   # writes loadwise.migrations-baseline.json; commit it
npx loadwise rel migrations                    # new migrations fail; baselined ones do not
```

`--baseline FILE` reads or writes another path. Exit codes: 0 passed, 1 findings in enforced migrations, 2 invalid input.

## API contract safety

`npx loadwise rel contracts [--changed-since REF] [--json]` compares the working tree with the merge base of `REF` (default `HEAD`) and flags changes that break API clients in OpenAPI and Swagger JSON or YAML, GraphQL SDL and NestJS request and response classes. `loadwise check --changed-since REF` includes the same findings. What is compared is in [API contract safety](https://loadwise.mintlify.app/checkers/reliability#api-contract-safety).

<!-- loadwise:rules:start checker=reliability group=api-contract-safety -->

<a id="api-enum-value-removed"></a>[`api-enum-value-removed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/api-enum-value-removed.md) · <a id="api-removed-field"></a>[`api-removed-field`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/api-removed-field.md) · <a id="api-removed-operation"></a>[`api-removed-operation`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/api-removed-operation.md) · <a id="api-required-input"></a>[`api-required-input`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/api-required-input.md) · <a id="api-type-changed"></a>[`api-type-changed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/reliability/api-type-changed.md)

<!-- loadwise:rules:end -->

# Maintainability checker

`loadwise maint` finds code that would benefit from a design review and enforces the architectural decisions a team has already made. Run it on a project folder with `npx loadwise maint .`, or `npx loadwise maint . --json`. The default `--fail-on contract` exits 1 only for a declared folder, data-access or query contract violation; design advisories stay visible and exit 0 on their own.

## What gets checked

<!-- loadwise:rules:start checker=maintainability group=what-gets-checked -->

<a id="arguments-object"></a>[`arguments-object`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/arguments-object.md) ·
<a id="data-access-boundary"></a>[`data-access-boundary`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/data-access-boundary.md) · <a id="deep-control-flow"></a>[`deep-control-flow`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/deep-control-flow.md) · <a id="dependency-cycle"></a>[`dependency-cycle`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/dependency-cycle.md) · <a id="deprecated-node-api"></a>[`deprecated-node-api`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/deprecated-node-api.md) · <a id="double-type-assertion"></a>[`double-type-assertion`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/double-type-assertion.md) · <a id="duplicate-implementation"></a>[`duplicate-implementation`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/duplicate-implementation.md) ·
<a id="explicit-any"></a>[`explicit-any`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/explicit-any.md) ·
<a id="file-placement"></a>[`file-placement`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/file-placement.md) · <a id="focused-test-committed"></a>[`focused-test-committed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/focused-test-committed.md) · <a id="folder-boundary"></a>[`folder-boundary`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/folder-boundary.md) ·
<a id="high-branch-complexity"></a>[`high-branch-complexity`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/high-branch-complexity.md) ·
<a id="large-class"></a>[`large-class`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/large-class.md) · <a id="large-module"></a>[`large-module`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/large-module.md) · <a id="long-parameter-list"></a>[`long-parameter-list`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/long-parameter-list.md) ·
<a id="node-callback-api"></a>[`node-callback-api`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/node-callback-api.md) ·
<a id="python-interactive-debugger"></a>[`python-interactive-debugger`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/python-interactive-debugger.md) ·
<a id="query-mutates-state"></a>[`query-mutates-state`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/query-mutates-state.md) ·
<a id="redundant-promise-wrapper"></a>[`redundant-promise-wrapper`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/redundant-promise-wrapper.md) ·
<a id="stray-console"></a>[`stray-console`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/stray-console.md) ·
<a id="then-chain-in-async"></a>[`then-chain-in-async`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/then-chain-in-async.md) · <a id="ts-suppression-without-reason"></a>[`ts-suppression-without-reason`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/ts-suppression-without-reason.md) · <a id="tsconfig-strict-disabled"></a>[`tsconfig-strict-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/tsconfig-strict-disabled.md) ·
<a id="unreferenced-file"></a>[`unreferenced-file`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unreferenced-file.md) · <a id="unsafe-wide-type"></a>[`unsafe-wide-type`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unsafe-wide-type.md) · <a id="unused-dependency"></a>[`unused-dependency`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unused-dependency.md) · <a id="unused-export"></a>[`unused-export`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unused-export.md) · <a id="unused-import"></a>[`unused-import`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unused-import.md) · <a id="unused-local-function"></a>[`unused-local-function`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unused-local-function.md) · <a id="unused-local-variable"></a>[`unused-local-variable`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/unused-local-variable.md) ·
<a id="var-declaration"></a>[`var-declaration`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/maintainability/var-declaration.md)

<!-- loadwise:rules:end -->

JS and TS use the TypeScript parser, and the optional ast-grep executable supplies parsers for Python, Go, Java, C#, Rust, PHP, Ruby, Kotlin, C and C++. File discovery is described in [What gets checked](https://loadwise.mintlify.app/checkers/maintainability#what-gets-checked).

## Project rules

Save team decisions (`boundaries`, `placement`, `dataAccess`, `limits` and `exclude`) in the `maintainability` section of `loadwise.config.json` at the project root, or pass `--config path/to/policy.json`. The [project rules guide](https://loadwise.mintlify.app/checkers/maintainability#project-rules) has an example and the meaning of each setting.

## A module graph in any language

For a language without import extraction, pass a module inventory and its edges as JSON with `--graph`:

```sh
npx loadwise maint . --graph modules.json --config policy.json
```

The [module graph guide](https://loadwise.mintlify.app/checkers/maintainability#a-module-graph-in-any-language) describes the file format.

# Security checker

`loadwise sec` reports code paths where input or missing scope can expose data. Findings are review prompts with a location, a rule ID, an impact level, a generic fix example and, where it is safe, a source-based fix.

```sh
npx loadwise sec                      # tsconfig.json or jsconfig.json in the current folder
npx loadwise sec -p tsconfig.json --json
npx loadwise sec src/orders.ts        # explicit files
npx loadwise sec --staged             # only findings on staged lines
npx loadwise sec deps --online        # known-vulnerable packages in the lockfile
npx loadwise sec polyglot src/        # ast-grep rules for Python, Go, Java, C#, Rust
```

Run `loadwise sec deps --help` or `loadwise sec polyglot --help` for the options specific to those checks.

It accepts the source-check flags of `loadwise perf`, including `--format`, `--min-impact`, `--baseline`, `--write-baseline`, `--loadwise-config`, `--workspace`, `--policy`, `--json`, `--all-findings` (older name `--include-contextual`), `--ignore`, `--fail-on`, `--fix` with `--yes` or `--only` and `--no-comments` or `--no-format`, `--staged` and `--changed-since`. `--engine js`, `--engine native` and `--native` were removed in 0.13. Coverage, contextual files and fix limits are in the [security guide](https://loadwise.mintlify.app/checkers/security).

## Rules

<!-- loadwise:rules:start checker=security group=rules -->

<a id="angular-bypass-security-trust"></a>[`angular-bypass-security-trust`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/angular-bypass-security-trust.md) · <a id="auth-route-without-rate-limit"></a>[`auth-route-without-rate-limit`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/auth-route-without-rate-limit.md) · <a id="azure-pipelines-script-injection"></a>[`azure-pipelines-script-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/azure-pipelines-script-injection.md) ·
<a id="bcrypt-low-cost"></a>[`bcrypt-low-cost`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/bcrypt-low-cost.md) · <a id="bitbucket-pipelines-script-injection"></a>[`bitbucket-pipelines-script-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/bitbucket-pipelines-script-injection.md) · <a id="bitbucket-pipelines-unpinned-image"></a>[`bitbucket-pipelines-unpinned-image`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/bitbucket-pipelines-unpinned-image.md) ·
<a id="circleci-script-injection"></a>[`circleci-script-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/circleci-script-injection.md) · <a id="circleci-unpinned-image"></a>[`circleci-unpinned-image`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/circleci-unpinned-image.md) · <a id="circleci-unpinned-orb"></a>[`circleci-unpinned-orb`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/circleci-unpinned-orb.md) · <a id="client-env-secret-exposed"></a>[`client-env-secret-exposed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/client-env-secret-exposed.md) · <a id="code-injection"></a>[`code-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/code-injection.md) · <a id="command-injection"></a>[`command-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/command-injection.md) · <a id="committed-secret"></a>[`committed-secret`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/committed-secret.md) · <a id="compose-hardcoded-secret"></a>[`compose-hardcoded-secret`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/compose-hardcoded-secret.md) · <a id="config-cors-credentials-any-origin"></a>[`config-cors-credentials-any-origin`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/config-cors-credentials-any-origin.md) · <a id="config-unsafe-security-header"></a>[`config-unsafe-security-header`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/config-unsafe-security-header.md) · <a id="cookie-missing-security-flags"></a>[`cookie-missing-security-flags`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/cookie-missing-security-flags.md) · <a id="cors-credentials-any-origin"></a>[`cors-credentials-any-origin`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/cors-credentials-any-origin.md) · <a id="cors-origin-regex-unanchored"></a>[`cors-origin-regex-unanchored`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/cors-origin-regex-unanchored.md) ·
<a id="database-error-in-response"></a>[`database-error-in-response`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/database-error-in-response.md) · <a id="discarded-signature-verification-result"></a>[`discarded-signature-verification-result`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/discarded-signature-verification-result.md) · <a id="dockerfile-add-remote-url"></a>[`dockerfile-add-remote-url`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dockerfile-add-remote-url.md) · <a id="dockerfile-npm-install"></a>[`dockerfile-npm-install`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dockerfile-npm-install.md) · <a id="dockerfile-runs-as-root"></a>[`dockerfile-runs-as-root`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dockerfile-runs-as-root.md) · <a id="dockerfile-secret-in-build"></a>[`dockerfile-secret-in-build`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dockerfile-secret-in-build.md) · <a id="dockerfile-unpinned-base-image"></a>[`dockerfile-unpinned-base-image`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dockerfile-unpinned-base-image.md) · <a id="dom-xss-sink"></a>[`dom-xss-sink`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dom-xss-sink.md) · <a id="drizzle-scope-unverified"></a>[`drizzle-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/drizzle-scope-unverified.md) · <a id="drizzle-sql-raw-dynamic"></a>[`drizzle-sql-raw-dynamic`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/drizzle-sql-raw-dynamic.md) ·
<a id="error-stack-in-response"></a>[`error-stack-in-response`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/error-stack-in-response.md) · <a id="escape-replace-incomplete"></a>[`escape-replace-incomplete`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/escape-replace-incomplete.md) · <a id="express-cookie-auth-missing-csrf"></a>[`express-cookie-auth-missing-csrf`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/express-cookie-auth-missing-csrf.md) · <a id="express-missing-helmet"></a>[`express-missing-helmet`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/express-missing-helmet.md) ·
<a id="frontend-storage-secret-token"></a>[`frontend-storage-secret-token`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/frontend-storage-secret-token.md) ·
<a id="github-actions-pull-request-target-checkout"></a>[`github-actions-pull-request-target-checkout`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/github-actions-pull-request-target-checkout.md) · <a id="github-actions-script-injection"></a>[`github-actions-script-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/github-actions-script-injection.md) · <a id="github-actions-unpinned-action"></a>[`github-actions-unpinned-action`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/github-actions-unpinned-action.md) · <a id="gitlab-ci-script-injection"></a>[`gitlab-ci-script-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/gitlab-ci-script-injection.md) · <a id="gitlab-ci-unpinned-image"></a>[`gitlab-ci-unpinned-image`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/gitlab-ci-unpinned-image.md) · <a id="gitlab-ci-unpinned-include"></a>[`gitlab-ci-unpinned-include`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/gitlab-ci-unpinned-include.md) · <a id="graphql-batching-unbounded"></a>[`graphql-batching-unbounded`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/graphql-batching-unbounded.md) · <a id="graphql-introspection-enabled"></a>[`graphql-introspection-enabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/graphql-introspection-enabled.md) · <a id="graphql-query-depth-unbounded"></a>[`graphql-query-depth-unbounded`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/graphql-query-depth-unbounded.md) ·
<a id="hardcoded-secret"></a>[`hardcoded-secret`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/hardcoded-secret.md) · <a id="hosting-redirect-external-wildcard"></a>[`hosting-redirect-external-wildcard`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/hosting-redirect-external-wildcard.md) ·
<a id="insecure-cipher"></a>[`insecure-cipher`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/insecure-cipher.md) · <a id="insecure-deserialization"></a>[`insecure-deserialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/insecure-deserialization.md) · <a id="insecure-random-for-secret"></a>[`insecure-random-for-secret`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/insecure-random-for-secret.md) ·
<a id="jenkinsfile-credential-interpolation"></a>[`jenkinsfile-credential-interpolation`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jenkinsfile-credential-interpolation.md) · <a id="jenkinsfile-script-injection"></a>[`jenkinsfile-script-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jenkinsfile-script-injection.md) · <a id="js-yaml-unsafe-schema"></a>[`js-yaml-unsafe-schema`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/js-yaml-unsafe-schema.md) · <a id="jsx-javascript-url"></a>[`jsx-javascript-url`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jsx-javascript-url.md) · <a id="jwt-decode-for-auth"></a>[`jwt-decode-for-auth`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jwt-decode-for-auth.md) · <a id="jwt-none-algorithm"></a>[`jwt-none-algorithm`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jwt-none-algorithm.md) · <a id="jwt-sign-without-expiry"></a>[`jwt-sign-without-expiry`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jwt-sign-without-expiry.md) · <a id="jwt-verify-without-algorithms"></a>[`jwt-verify-without-algorithms`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jwt-verify-without-algorithms.md) · <a id="jwt-weak-secret-literal"></a>[`jwt-weak-secret-literal`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/jwt-weak-secret-literal.md) ·
<a id="knex-raw-dynamic-text"></a>[`knex-raw-dynamic-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/knex-raw-dynamic-text.md) · <a id="knex-scope-unverified"></a>[`knex-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/knex-scope-unverified.md) · <a id="kubernetes-privileged-container"></a>[`kubernetes-privileged-container`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/kubernetes-privileged-container.md) · <a id="kysely-scope-unverified"></a>[`kysely-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/kysely-scope-unverified.md) · <a id="kysely-sql-raw-dynamic"></a>[`kysely-sql-raw-dynamic`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/kysely-sql-raw-dynamic.md) ·
<a id="ldap-filter-injection"></a>[`ldap-filter-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/ldap-filter-injection.md) ·
<a id="mass-assignment"></a>[`mass-assignment`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mass-assignment.md) · <a id="mikro-orm-dynamic-query-text"></a>[`mikro-orm-dynamic-query-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mikro-orm-dynamic-query-text.md) · <a id="mikro-orm-scope-unverified"></a>[`mikro-orm-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mikro-orm-scope-unverified.md) · <a id="mongodb-scope-unverified"></a>[`mongodb-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mongodb-scope-unverified.md) · <a id="mongoose-scope-unverified"></a>[`mongoose-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mongoose-scope-unverified.md) · <a id="mysql-dynamic-query-text"></a>[`mysql-dynamic-query-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mysql-dynamic-query-text.md) · <a id="mysql-object-placeholder-injection"></a>[`mysql-object-placeholder-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/mysql-object-placeholder-injection.md) ·
<a id="nest-validation-without-whitelist"></a>[`nest-validation-without-whitelist`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/nest-validation-without-whitelist.md) · <a id="next-image-any-remote-host"></a>[`next-image-any-remote-host`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/next-image-any-remote-host.md) · <a id="nginx-proxy-pass-request-host"></a>[`nginx-proxy-pass-request-host`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/nginx-proxy-pass-request-host.md) · <a id="nosql-operator-injection"></a>[`nosql-operator-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/nosql-operator-injection.md) ·
<a id="open-redirect"></a>[`open-redirect`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/open-redirect.md) ·
<a id="package-script-remote-code"></a>[`package-script-remote-code`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/package-script-remote-code.md) · <a id="package-script-tls-verification-disabled"></a>[`package-script-tls-verification-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/package-script-tls-verification-disabled.md) · <a id="password-hash-in-response"></a>[`password-hash-in-response`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/password-hash-in-response.md) · <a id="path-traversal"></a>[`path-traversal`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/path-traversal.md) · <a id="pg-dynamic-query-text"></a>[`pg-dynamic-query-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/pg-dynamic-query-text.md) · <a id="plaintext-password-storage"></a>[`plaintext-password-storage`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/plaintext-password-storage.md) · <a id="postmessage-missing-origin-check"></a>[`postmessage-missing-origin-check`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/postmessage-missing-origin-check.md) · <a id="prisma-operator-injection"></a>[`prisma-operator-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/prisma-operator-injection.md) · <a id="prisma-raw-unsafe-dynamic"></a>[`prisma-raw-unsafe-dynamic`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/prisma-raw-unsafe-dynamic.md) · <a id="prisma-scope-unverified"></a>[`prisma-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/prisma-scope-unverified.md) · <a id="prototype-pollution"></a>[`prototype-pollution`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/prototype-pollution.md) ·
<a id="raw-content-disposition-filename"></a>[`raw-content-disposition-filename`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/raw-content-disposition-filename.md) · <a id="react-dangerously-set-inner-html"></a>[`react-dangerously-set-inner-html`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/react-dangerously-set-inner-html.md) · <a id="reflected-xss-response"></a>[`reflected-xss-response`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/reflected-xss-response.md) · <a id="regex-catastrophic-backtracking"></a>[`regex-catastrophic-backtracking`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/regex-catastrophic-backtracking.md) · <a id="regex-from-input"></a>[`regex-from-input`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/regex-from-input.md) · <a id="request-selected-executable"></a>[`request-selected-executable`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/request-selected-executable.md) ·
<a id="secret-compared-non-constant-time"></a>[`secret-compared-non-constant-time`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/secret-compared-non-constant-time.md) · <a id="secret-in-log"></a>[`secret-in-log`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/secret-in-log.md) · <a id="secret-in-url-query"></a>[`secret-in-url-query`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/secret-in-url-query.md) · <a id="sequelize-dynamic-query-text"></a>[`sequelize-dynamic-query-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/sequelize-dynamic-query-text.md) · <a id="sequelize-scope-unverified"></a>[`sequelize-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/sequelize-scope-unverified.md) · <a id="server-action-missing-auth"></a>[`server-action-missing-auth`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/server-action-missing-auth.md) · <a id="sqlite-dynamic-query-text"></a>[`sqlite-dynamic-query-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/sqlite-dynamic-query-text.md) · <a id="ssrf-redirect-bypass"></a>[`ssrf-redirect-bypass`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/ssrf-redirect-bypass.md) · <a id="ssrf-request-url"></a>[`ssrf-request-url`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/ssrf-request-url.md) · <a id="storage-object-public-acl"></a>[`storage-object-public-acl`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/storage-object-public-acl.md) ·
<a id="template-autoescape-disabled"></a>[`template-autoescape-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/template-autoescape-disabled.md) · <a id="template-injection"></a>[`template-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/template-injection.md) · <a id="template-javascript-url"></a>[`template-javascript-url`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/template-javascript-url.md) · <a id="template-raw-html-binding"></a>[`template-raw-html-binding`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/template-raw-html-binding.md) · <a id="terraform-admin-port-open-to-world"></a>[`terraform-admin-port-open-to-world`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/terraform-admin-port-open-to-world.md) · <a id="terraform-database-publicly-accessible"></a>[`terraform-database-publicly-accessible`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/terraform-database-publicly-accessible.md) · <a id="terraform-hardcoded-credential"></a>[`terraform-hardcoded-credential`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/terraform-hardcoded-credential.md) · <a id="terraform-storage-bucket-public"></a>[`terraform-storage-bucket-public`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/terraform-storage-bucket-public.md) · <a id="terraform-storage-encryption-disabled"></a>[`terraform-storage-encryption-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/terraform-storage-encryption-disabled.md) · <a id="tls-verification-disabled"></a>[`tls-verification-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/tls-verification-disabled.md) · <a id="trust-boundary-violation"></a>[`trust-boundary-violation`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/trust-boundary-violation.md) · <a id="typeorm-dynamic-query-text"></a>[`typeorm-dynamic-query-text`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/typeorm-dynamic-query-text.md) · <a id="typeorm-scope-unverified"></a>[`typeorm-scope-unverified`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/typeorm-scope-unverified.md) ·
<a id="upload-client-filename"></a>[`upload-client-filename`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/upload-client-filename.md) ·
<a id="vm-sandbox-escape"></a>[`vm-sandbox-escape`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/vm-sandbox-escape.md) · <a id="vue-v-html-unsanitized"></a>[`vue-v-html-unsanitized`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/vue-v-html-unsanitized.md) ·
<a id="weak-hash"></a>[`weak-hash`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/weak-hash.md) · <a id="weak-password-hash"></a>[`weak-password-hash`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/weak-password-hash.md) · <a id="web-server-directory-listing"></a>[`web-server-directory-listing`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/web-server-directory-listing.md) · <a id="web-server-legacy-tls"></a>[`web-server-legacy-tls`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/web-server-legacy-tls.md) · <a id="web-server-version-exposed"></a>[`web-server-version-exposed`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/web-server-version-exposed.md) · <a id="webhook-body-without-verification"></a>[`webhook-body-without-verification`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/webhook-body-without-verification.md) ·
<a id="xml-external-entities"></a>[`xml-external-entities`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/xml-external-entities.md) · <a id="xpath-injection"></a>[`xpath-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/xpath-injection.md) ·
<a id="zip-slip-extraction"></a>[`zip-slip-extraction`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/zip-slip-extraction.md)

<!-- loadwise:rules:end -->

Secret, Compose and Dockerfile rules read project files rather than TypeScript; [Rules](https://loadwise.mintlify.app/checkers/security#rules) explains which files they read and which placeholder values they accept.

## Polyglot source checks

`npx loadwise sec polyglot src/` checks Python, Go, Java, C# and Rust files with the optional ast-grep binary. These are syntactic patterns without taint tracking: confirm that untrusted input can reach the call. See [Polyglot source checks](https://loadwise.mintlify.app/checkers/security#polyglot-source-checks).

<!-- loadwise:rules:start checker=security group=polyglot-source-checks -->

<a id="csharp-binaryformatter-request-deserialization"></a>[`csharp-binaryformatter-request-deserialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/csharp-binaryformatter-request-deserialization.md) · <a id="csharp-ef-from-sql-raw"></a>[`csharp-ef-from-sql-raw`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/csharp-ef-from-sql-raw.md) · <a id="csharp-process-start"></a>[`csharp-process-start`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/csharp-process-start.md) ·
<a id="go-exec-command-shell"></a>[`go-exec-command-shell`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/go-exec-command-shell.md) · <a id="go-sql-sprintf-injection"></a>[`go-sql-sprintf-injection`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/go-sql-sprintf-injection.md) · <a id="go-tls-insecure-skip-verify"></a>[`go-tls-insecure-skip-verify`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/go-tls-insecure-skip-verify.md) ·
<a id="java-des-cipher"></a>[`java-des-cipher`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/java-des-cipher.md) · <a id="java-objectinputstream-request-deserialization"></a>[`java-objectinputstream-request-deserialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/java-objectinputstream-request-deserialization.md) · <a id="java-runtime-exec"></a>[`java-runtime-exec`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/java-runtime-exec.md) · <a id="java-sql-string-concat"></a>[`java-sql-string-concat`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/java-sql-string-concat.md) ·
<a id="python-insecure-deserialization"></a>[`python-insecure-deserialization`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/python-insecure-deserialization.md) · <a id="python-requests-tls-verify-disabled"></a>[`python-requests-tls-verify-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/python-requests-tls-verify-disabled.md) · <a id="python-sqlite-unbound-value"></a>[`python-sqlite-unbound-value`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/python-sqlite-unbound-value.md) · <a id="python-subprocess-shell-true"></a>[`python-subprocess-shell-true`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/python-subprocess-shell-true.md) · <a id="python-unsafe-yaml-load"></a>[`python-unsafe-yaml-load`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/python-unsafe-yaml-load.md) ·
<a id="rust-command-shell"></a>[`rust-command-shell`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/rust-command-shell.md) · <a id="rust-reqwest-danger-accept-invalid-certs"></a>[`rust-reqwest-danger-accept-invalid-certs`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/rust-reqwest-danger-accept-invalid-certs.md) · <a id="rust-unsafe-raw-pointer-deref"></a>[`rust-unsafe-raw-pointer-deref`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/rust-unsafe-raw-pointer-deref.md)

<!-- loadwise:rules:end -->

## Dependency checks

`loadwise sec deps --online [directory]` reads the npm, pnpm, Yarn, Cargo, Deno or Bun lockfile and asks the [OSV database](https://osv.dev) about every pinned package version. It sends package names, ecosystems and versions, and caches answers for 24 hours. The network is opt-in: `loadwise sec --online` and `loadwise check --online` add these findings to their security report. Supported lockfiles, `LOADWISE_OSV_URL` mirrors and cache settings are in [Dependency checks](https://loadwise.mintlify.app/checkers/security#dependency-checks).

<!-- loadwise:rules:start checker=security group=dependency-checks -->

<a id="dependency-known-vulnerability"></a>[`dependency-known-vulnerability`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/security/dependency-known-vulnerability.md)

<!-- loadwise:rules:end -->

## Project-defined row scopes

Row-scope checks read `prismaScopes`, `drizzleScopes`, `kyselyScopes`, `typeormScopes`, `sequelizeScopes`, `mongooseScopes`, `mongodbScopes`, `mikroOrmScopes` and `knexScopes` from the `performance` section of `loadwise.config.json` (see [Project-defined access policy](#project-defined-access-policy)) and start only when the project names the model or table, its scoped property and the trusted helper that supplies an authorized scalar. The [row scopes guide](https://loadwise.mintlify.app/checkers/security#project-defined-row-scopes) shows each setting and what the checks assume.

# Accessibility checker

`loadwise a11y` finds markup that people using screen readers, keyboards or zoom cannot use. It reads JSX and inline Angular templates from the TypeScript program and markup files such as `.html`, `.vue` and `.svelte` from the project folders, and shares the source check of `loadwise perf`. `loadwise check` skips it with a note on a project with no frontend sources. Details are in the [accessibility guide](https://loadwise.mintlify.app/checkers/accessibility).

```sh
npx loadwise a11y -p tsconfig.json    # JSX, Angular templates and the project's markup files
npx loadwise a11y src/index.html      # explicit markup files
npx loadwise a11y --fix --only <id>   # apply one generated fix
```

## Rules

<!-- loadwise:rules:start checker=accessibility group=rules -->

<a id="a11y-aria-hidden-focus"></a>[`a11y-aria-hidden-focus`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-aria-hidden-focus.md) · <a id="a11y-aria-role-missing-checked"></a>[`a11y-aria-role-missing-checked`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-aria-role-missing-checked.md) · <a id="a11y-button-missing-name"></a>[`a11y-button-missing-name`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-button-missing-name.md) · <a id="a11y-button-missing-type"></a>[`a11y-button-missing-type`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-button-missing-type.md) · <a id="a11y-clickable-non-interactive"></a>[`a11y-clickable-non-interactive`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-clickable-non-interactive.md) · <a id="a11y-competing-autofocus"></a>[`a11y-competing-autofocus`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-competing-autofocus.md) · <a id="a11y-data-table-missing-headers"></a>[`a11y-data-table-missing-headers`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-data-table-missing-headers.md) · <a id="a11y-heading-level-skipped"></a>[`a11y-heading-level-skipped`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-heading-level-skipped.md) · <a id="a11y-html-invalid-lang"></a>[`a11y-html-invalid-lang`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-html-invalid-lang.md) · <a id="a11y-html-missing-lang"></a>[`a11y-html-missing-lang`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-html-missing-lang.md) · <a id="a11y-iframe-missing-title"></a>[`a11y-iframe-missing-title`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-iframe-missing-title.md) · <a id="a11y-img-missing-alt"></a>[`a11y-img-missing-alt`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-img-missing-alt.md) · <a id="a11y-input-missing-autocomplete"></a>[`a11y-input-missing-autocomplete`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-input-missing-autocomplete.md) · <a id="a11y-invalid-aria"></a>[`a11y-invalid-aria`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-invalid-aria.md) · <a id="a11y-invalid-id-reference"></a>[`a11y-invalid-id-reference`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-invalid-id-reference.md) · <a id="a11y-link-text-not-descriptive"></a>[`a11y-link-text-not-descriptive`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-link-text-not-descriptive.md) · <a id="a11y-media-autoplay"></a>[`a11y-media-autoplay`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-media-autoplay.md) · <a id="a11y-missing-form-label"></a>[`a11y-missing-form-label`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-missing-form-label.md) · <a id="a11y-nested-interactive"></a>[`a11y-nested-interactive`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-nested-interactive.md) · <a id="a11y-placeholder-link-action"></a>[`a11y-placeholder-link-action`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-placeholder-link-action.md) · <a id="a11y-positive-tabindex"></a>[`a11y-positive-tabindex`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-positive-tabindex.md) · <a id="a11y-svg-image-missing-name"></a>[`a11y-svg-image-missing-name`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-svg-image-missing-name.md) · <a id="a11y-video-captions-review"></a>[`a11y-video-captions-review`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-video-captions-review.md) · <a id="a11y-viewport-zoom-disabled"></a>[`a11y-viewport-zoom-disabled`](https://github.com/loadwise-dev/loadwise/blob/main/docs/rules/accessibility/a11y-viewport-zoom-disabled.md)

<!-- loadwise:rules:end -->

</details>

# Verification and development

[PERFORMANCE.md](https://github.com/loadwise-dev/loadwise/blob/main/PERFORMANCE.md) has scan-time and memory measurements, and the [0.14.0 accuracy report](https://github.com/loadwise-dev/loadwise/blob/main/bench/corpus/reviews/0.14.0.md) reports precision, recall and label coverage for four checkers. To develop Loadwise itself, see [CONTRIBUTING.md](https://github.com/loadwise-dev/loadwise/blob/main/CONTRIBUTING.md).

# Sponsors

Error monitoring, uptime checks, and scheduled-job monitoring for Loadwise are sponsored by **[Sentry](https://sentry.io)** through the Sentry Open Source Program.

Pull requests get free AI code review from **[CodeRabbit](https://coderabbit.ai)**, **[Sourcery](https://www.sourcery.ai/)**, and **[Revix](https://www.revix.ai/)**. The rotation moves to the next reviewer when a provider hits its quota.

# License

Licensed under the [Apache License 2.0](https://github.com/loadwise-dev/loadwise/blob/main/LICENSE). Copyright © 2026-2027 Ibrahim Hafez.

[Open Source Alternative](https://opensourcealternative.dev/)
