---
title: "Architecture"
description: "How a Loadwise scan flows from the CLI through the checkers to reports and fixes."
---

A high-level map of how Loadwise is built.

## Overview

```
bin/loadwise.ts ──► bin/go-check.ts ──► loadwise-engine (Go, engine/)
   │                 every command except the two below
   ▼
--version, perf db
```

## CLI entry

`bin/loadwise.ts` answers `--version` and runs `perf db`. `bin/go-check.ts` finds the engine and starts it for every other command: scans, `fix`, `explain`, `completion`, `report-fp`, `lsp`, `editor`, `agent`, `baseline`, `--watch` and `--tui`. The engine writes the help texts too.

`perf db` stays in Node because it connects to live databases through the project's own drivers. Node reads and normalizes the PostgreSQL, MySQL or MongoDB catalog, and the engine checks it in the same session used for plan inspections. A missing engine stops the inspection with an error. The Node `scan()` API, the GitHub Action runner and the editor extension are TypeScript or JavaScript because their hosts load them directly.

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

`engine/internal/fix` selects fixes by checker, id or scope, and previews them by default. For scoped fixes it checks the proposed hunks against the workspace and changed lines, then rechecks the final file contents and scope before writing. Staged mode edits the working tree and leaves the index alone.

On apply, it refuses a JavaScript or TypeScript file whose new text parses worse than the original; other files get no syntax check. It refuses edits that add selected type errors to modified TypeScript files covered by a usable `tsconfig.json`, and `--no-verify-types` turns that off. Neither replaces your own build and tests. Replacements and backups are staged before each file is committed. If a later write fails, it attempts rollback and reports any originals it could not restore. `engine/internal/fixhistory` records and undoes applied fixes. Applied edits are formatted with the project's own Prettier, or Biome when `LOADWISE_ALLOW_BIOME=1`, unless `--no-format` is passed. Prettier runs in a small Node helper, because it and its plugins are JavaScript.

## Reporting formats

The engine renders the text report, baselines, impact levels and the `--format` outputs, including SARIF, GitHub annotations, JUnit and HTML.

`check --json` can include `_coverage` for incomplete or inapplicable checkers. A missing report is different from a report with an empty `findings` array. `--confidence` adds confidence and verification details to JSON findings.

The Node API in `lib/shared/node-scan.ts` runs `check --json` in a child process. `scan()` returns a status of `complete`, `incomplete` or `invalid-input` alongside the exit code and diagnostic notes. An incomplete scan can still have a usable partial report. `types/scan.d.ts` defines the public contract.

## Editors and agents

`engine/internal/editorserver` is the language server behind `loadwise lsp`, and `engine/internal/editorsetup` runs `loadwise editor setup` and `doctor`. When workspace folders overlap, the server deduplicates findings using the deepest folder’s settings. `editor/` is the VS Code-compatible extension packaged as VSIX, and `integrations/` holds the Zed, Sublime Text and Eclipse clients. `engine/internal/agentinit`, `agentcmd` and `agentreview` implement `loadwise agent`: instructions, the MCP server, pending reports, history and `verify`. `engine/internal/edithook` is the after-edit hook that `agent init` registers.

## Other languages

`polyglot/` holds ast-grep rules for Python, Go, Java, C#, Rust, Kotlin, PHP and Ruby. Maintainability also covers C and C++. The engine runs the optional ast-grep binary (from the `@ast-grep/cli-<platform>` package) and parses its JSON output.

## GitHub Action

`action.yml` invokes `bin/github-action.ts` to run the combined check, write a job summary and set `exit-code` and `coverage`. Coverage is `complete` or `incomplete` independently of the findings threshold. A checker explicitly marked `not-applicable` counts as covered.

With `strict-coverage: true`, incomplete coverage forces exit code 2. With `upload-sarif: true` (the default), the runner writes `sarif-file` when it has a report and the exit code is 0 or 1. Exit code 2 withholds SARIF.
