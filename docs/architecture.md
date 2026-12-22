---
title: "Architecture"
description: "How a Loadwise scan flows from the CLI through the checkers to reports and fixes."
---

A high-level map of how Loadwise is built.

## Overview

```
bin/loadwise.ts ──► lib/shared/cli-dispatch.ts
   │ explain, lsp, editor,      │ perf | rel | maint | sec | a11y ──► lib/<checker>/cli.ts
   │ agent, report-fp,          │ fix ──► lib/shared/fix.ts ──► lib/shared/fix/*
   │ completion                 │ check (default) ──► lib/shared/check.ts
   ▼                            ▼
own modules           lib/shared/reporting/pillars.ts
                         │  scan cache lookup (lib/shared/analysis/scan-cache.ts)
                         │  one child `node loadwise <checker>` per checker,
                         │  or one shared child for several source checkers
                         ▼
              lib/<checker>: TypeScript program (lib/performance/projects.ts,
              native engine in lib/performance/engine) ► per-file analyzers ►
              function summaries / taint ► findings
                         ▼
              lib/shared/reporting + lib/shared/formats ► text, JSON, SARIF, ...
```

## CLI entry

`bin/loadwise.ts` handles `--version`, `--help`, crash-reporting opt-in and the heap limit, then lazily imports the module for the command. Commands such as `explain`, `lsp`, `editor`, `agent` and `report-fp` are routed there. Everything else goes to `lib/shared/cli-dispatch.ts`. It sends `perf`, `rel`, `maint`, `sec` and `a11y` to the `cli.ts` of each checker folder, `fix` to `lib/shared/fix.ts`, and `check` (also the default) to `lib/shared/check.ts`.

## `check` orchestration

`lib/shared/check.ts` validates the options, selects checkers and builds their arguments. `lib/shared/reporting/pillars.ts` can run a checker in its own Node process or share one type-checked pass across performance, reliability, security and accessibility. Maintainability runs separately. The parent reads reports from stdout, keeps stderr diagnostics and receives metadata such as file observations over IPC.

A shared child returns a separate result for each checker. If one checker fails, the parent keeps the other completed reports. If the process stops without a valid envelope for all requested checkers, the parent marks the shared results incomplete. Neither failure is cached.

## TypeScript programs

`lib/performance/projects.ts` finds the project's `tsconfig.json` or `jsconfig.json`, or the workspace packages without one, and creates the TypeScript program with `ts.createProgram`. The bundled TypeScript is 6.0.3. The optional `@typescript/typescript-*` package for the platform provides the TypeScript 7 native engine, used through the vendored API in `lib/performance/vendor/typescript` and loaded by `lib/performance/engine/`. The default `--engine auto`, explicit `--engine js` and the shared source child of `check` use the JS engine. Standalone source checks select the native engine with `--engine native`.

## Analysis

- **Per-file analyzers.** Each checker folder (`lib/performance`, `lib/reliability`, `lib/maintainability`, `lib/security`, `lib/accessibility`) holds topic folders of rules that walk each source file's AST. Performance, reliability, security and accessibility analyzers get the type checker from the TypeScript program. Maintainability's common analyzer (`lib/maintainability/analysis/analyze-source.ts`) parses each file on its own with `ts.createSourceFile` and has no type checker; only a few maintainability rules, such as `quality/type-safety-hygiene.ts`, are type-aware. Accessibility also reads static markup (HTML, Vue, Svelte, Angular, Astro and Jinja templates). Security also reads lockfiles, environment templates, Dockerfiles, Compose files, Kubernetes manifests, GitHub Actions workflows and composite actions, GitLab CI, Azure Pipelines, CircleCI and Bitbucket Pipelines files, Jenkinsfiles, Terraform `.tf` files, Nginx and Apache configuration, static hosting configuration (`vercel.json`, `netlify.toml`, `_headers`, `_redirects`) and `package.json` scripts (see [infrastructure coverage](/infrastructure-coverage)).
- **Interprocedural summaries.** `lib/shared/analysis/function-summaries.ts` summarizes project functions (for example, which parameters a function validates) so rules can look through calls. The security checker's demand-driven backward taint analysis in `lib/security/taint/` starts at a sink and asks whether its argument traces to request data, using those summaries.
- **Call graph.** `lib/shared/analysis/hot-path-graph.ts` ranks performance findings on hot paths.

## Scan cache

`lib/shared/analysis/scan-cache.ts` caches completed runs using a SHA-256 key that includes the tool build, arguments, environment, Git file inventory, configuration and installation metadata. `scan-cache-observations.ts` rechecks additional inputs the child read, including ignored files, before reusing a result. Changed-line, workspace-filtered and online scans bypass this cache.

Entries live under the user cache directory, or `LOADWISE_SCAN_CACHE_ROOT` when it is an absolute path, and `scan-cache-storage.ts` reads and writes them. Before using a directory or an entry, `trustedCacheDirectory` and `trustedCacheEntry` check symlinks and hard-link count, and on POSIX systems also ownership and permissions. Windows has no owner or mode bits in `fs.Stats`, so there the resolved cache directory must instead lie inside the user's profile or `LOCALAPPDATA`; otherwise the run is uncached.

## Changed-line mode

Changed-line mode filters reported findings. A checker may still read the whole project for context. `lib/shared/changed-lines.ts` reads `git diff` for `--staged`, `--uncommitted` or `--changed-since <ref>` and returns the changed line ranges per file. The reports keep only findings that overlap those ranges, except dependency vulnerability findings, which are always kept, and maintainability's file-level `file-placement` findings, which are kept for every changed file.

## Fix pipeline

`lib/shared/fix.ts` and `lib/shared/fix/` select fixes by checker, id or scope, and preview them by default. Each checker's `site-fixes/` folder builds the edits. For scoped fixes, `fix-scope.ts` checks the proposed hunks against the workspace and changed lines, then rechecks the final file contents and scope before writing. Staged mode edits the working tree and leaves the index alone.

On apply, `fix-safety.ts` refuses a JavaScript or TypeScript file whose new text parses worse than the original; other files get no syntax check. `fix-typecheck.ts` refuses edits that add selected type errors to modified TypeScript files covered by a usable `tsconfig.json`, and `--no-verify-types` turns it off. Neither replaces your own build and tests. `project-file-access.ts` stages replacements and backups before committing each file. If a later write fails, it attempts rollback and reports any originals it could not restore. `fix-history.ts` and `fix-reverse.ts` record and undo applied fixes. Applied edits are formatted with the project's own Prettier, or Biome when `LOADWISE_ALLOW_BIOME=1`, unless `--no-format` is passed.

## Reporting formats

`lib/shared/reporting/` renders the text report, baselines and impact levels. `lib/shared/formats/` renders `--format` outputs: SARIF (with CWE tags from `security-cwe.ts`), GitHub annotations, JUnit, HTML and others.

`check --json` can include `_coverage` for incomplete or inapplicable checkers. A missing report is different from a report with an empty `findings` array. `--confidence` adds confidence and verification details to JSON findings.

The Node API in `lib/shared/node-scan.ts` runs `check --json` in a child process. `scan()` returns a status of `complete`, `incomplete` or `invalid-input` alongside the exit code and diagnostic notes. An incomplete scan can still have a usable partial report. `types/scan.d.ts` defines the public contract.

## Editors and agents

`lib/editor/` implements the language server behind `loadwise lsp` (`language-server.ts`) and `loadwise editor setup`. `scan-session.ts` can share a markup scan between performance and accessibility. When workspace folders overlap, `workspace-diagnostics.ts` deduplicates findings using the deepest folder’s settings. `editor/` is the VS Code-compatible extension packaged as VSIX, and `integrations/` holds the Zed, Sublime Text and Eclipse clients. `lib/shared/agent/` implements `loadwise agent`: instructions, the MCP server, pending reports, history and `verify`.

## Other languages

`polyglot/` holds ast-grep rules for Python, Go, Java, C#, Rust, Kotlin, PHP and Ruby. Maintainability also covers C and C++. `lib/performance/polyglot.ts` and `lib/maintainability/polyglot.ts` run the optional ast-grep binary (from the `@ast-grep/cli-<platform>` package) and parse its JSON output.

## GitHub Action

`action.yml` invokes `bin/github-action.ts` to run the combined check, write a job summary and set `exit-code` and `coverage`. Coverage is `complete` or `incomplete` independently of the findings threshold. A checker explicitly marked `not-applicable` counts as covered.

With `strict-coverage: true`, incomplete coverage forces exit code 2. With `upload-sarif: true` (the default), the runner writes `sarif-file` when it has a report and the exit code is 0 or 1. Exit code 2 withholds SARIF.
