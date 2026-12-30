---
title: "Architecture"
description: "How a Loadwise scan flows from the CLI through the checkers to reports and fixes."
---

A high-level map of how Loadwise is built.

## Overview

```
bin/loadwise.ts ──► bin/go-check.ts ──► loadwise-engine (Go, engine/)
   │                 check, perf, rel, maint, sec, a11y,
   │                 perf plan, perf traces, rel contracts, rel migrations, sec dockerfile
   ▼
lib/shared/cli-dispatch.ts and the command modules in lib/
   explain, lsp, editor, agent, report-fp, completion, fix,
   perf db | polyglot
```

## CLI entry

`bin/loadwise.ts` handles `--version`, `--help` and crash-reporting opt-in. `bin/go-check.ts` starts the engine for scans, before the CLI loads any command module. Other commands are TypeScript modules under `lib/`; `fix` and `--fix` get their findings and edits from the engine and write the files in TypeScript.

For `perf plan` and `perf traces`, the launcher starts the Go command directly. Go parses the options, reads the bounded file, analyzes the document and formats the report. During `perf db`, Node reads and normalizes the PostgreSQL, MySQL or MongoDB catalog. Go checks the catalog in the same engine session used for plan inspections. A missing engine stops the inspection with an error. Live database connections and standalone polyglot orchestration still use Node.

## The scan engine

The engine is a Go program in `engine/`, distributed as one `@loadwise/engine-<platform>-<arch>` package per platform. `lib/shared/system/engine-binary.ts` finds it: `LOADWISE_ENGINE_BINARY`, then `engine/bin` in a checkout, then the installed package, whose version and SHA-256 must match what `loadwise` pins.

It finds the project's `tsconfig.json` or `jsconfig.json`, or the workspace packages without one, and builds programs with [TypeScript's Go compiler](https://github.com/microsoft/typescript-go). One process serves all selected checkers, so they share the programs. See the [engine README](https://github.com/loadwise-dev/loadwise/blob/main/engine/README.md).

## Analysis

- **Rules** live in `engine/internal/rules/<checker>`, with shared analysis in `engine/internal/shared`. Performance, reliability, security and accessibility rules can use the type checker. Accessibility also reads static markup (HTML, Vue, Svelte, Angular, Astro and Jinja templates). Security also reads lockfiles, environment templates, Dockerfiles, Compose files, Kubernetes manifests, CI workflows, Terraform, web server and hosting configuration and `package.json` scripts (see [infrastructure coverage](/infrastructure-coverage)).
- **Interprocedural summaries.** Rules look through calls with summaries of project functions. The security checker traces from a sink back to request data.
- **Call graph.** Performance findings are ranked by how close they are to a request or job entry.

## Changed-line mode

Changed-line mode filters reported findings. A checker may still read the whole project for context. The engine reads `git diff` for `--staged`, `--uncommitted` or `--changed-since <ref>` and takes the changed line ranges per file. The reports keep only findings that overlap those ranges, except dependency vulnerability findings, which are always kept, and maintainability's file-level `file-placement` findings, which are kept for every changed file.

## Fix pipeline

`lib/shared/fix.ts` and `lib/shared/fix/` select fixes by checker, id or scope, and preview them by default. The engine builds the edits. For scoped fixes, `fix-scope.ts` checks the proposed hunks against the workspace and changed lines, then rechecks the final file contents and scope before writing. Staged mode edits the working tree and leaves the index alone.

On apply, `fix-safety.ts` refuses a JavaScript or TypeScript file whose new text parses worse than the original; other files get no syntax check. `fix-typecheck.ts` refuses edits that add selected type errors to modified TypeScript files covered by a usable `tsconfig.json`, and `--no-verify-types` turns it off. Neither replaces your own build and tests. `project-file-access.ts` stages replacements and backups before committing each file. If a later write fails, it attempts rollback and reports any originals it could not restore. `fix-history.ts` and `fix-reverse.ts` record and undo applied fixes. Applied edits are formatted with the project's own Prettier, or Biome when `LOADWISE_ALLOW_BIOME=1`, unless `--no-format` is passed.

## Reporting formats

The engine renders the text report, baselines, impact levels and the `--format` outputs, including SARIF, GitHub annotations, JUnit and HTML.

`check --json` can include `_coverage` for incomplete or inapplicable checkers. A missing report is different from a report with an empty `findings` array. `--confidence` adds confidence and verification details to JSON findings.

The Node API in `lib/shared/node-scan.ts` runs `check --json` in a child process. `scan()` returns a status of `complete`, `incomplete` or `invalid-input` alongside the exit code and diagnostic notes. An incomplete scan can still have a usable partial report. `types/scan.d.ts` defines the public contract.

## Editors and agents

`lib/editor/` implements the language server behind `loadwise lsp` (`language-server.ts`) and `loadwise editor setup`. When workspace folders overlap, `workspace-diagnostics.ts` deduplicates findings using the deepest folder’s settings. `editor/` is the VS Code-compatible extension packaged as VSIX, and `integrations/` holds the Zed, Sublime Text and Eclipse clients. `lib/shared/agent/` implements `loadwise agent`: instructions, the MCP server, pending reports, history and `verify`.

## Other languages

`polyglot/` holds ast-grep rules for Python, Go, Java, C#, Rust, Kotlin, PHP and Ruby. Maintainability also covers C and C++. The engine (maintainability) and `lib/performance/polyglot.ts` (the `polyglot` commands) run the optional ast-grep binary (from the `@ast-grep/cli-<platform>` package) and parse its JSON output.

## GitHub Action

`action.yml` invokes `bin/github-action.ts` to run the combined check, write a job summary and set `exit-code` and `coverage`. Coverage is `complete` or `incomplete` independently of the findings threshold. A checker explicitly marked `not-applicable` counts as covered.

With `strict-coverage: true`, incomplete coverage forces exit code 2. With `upload-sarif: true` (the default), the runner writes `sarif-file` when it has a report and the exit code is 0 or 1. Exit code 2 withholds SARIF.
