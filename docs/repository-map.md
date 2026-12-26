---
title: "Repository map"
description: "Where the CLI, checkers, tests, benchmarks and docs live, and which file holds each kind of guidance."
---

A starting point for human and AI contributors. Each row names a folder and the canonical file to read before changing it, so you can find the right guidance without loading the whole repository.

## Guidance

| Read                                                                                          | For                                                                                     |
| --------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| [CONTRIBUTING.md](https://github.com/loadwise-dev/loadwise/blob/main/CONTRIBUTING.md)         | Setup, source conventions, tests, benchmarks, pull request rules and releases.          |
| [AGENTS.md](https://github.com/loadwise-dev/loadwise/blob/main/AGENTS.md)                     | Repository rules for coding agents. `CLAUDE.md` imports it.                             |
| [Contributing guide](https://loadwise.mintlify.app/contributing)                              | The walkthrough of one rule from detector to verified fix, with the commands to run it. |
| [AI coding agents](https://loadwise.mintlify.app/ai-agents)                                   | How an agent scans, reads findings, applies fixes and verifies outcomes.                |
| [changes/README.md](https://github.com/loadwise-dev/loadwise/blob/main/changes/README.md)     | The changelog fragment each pull request adds.                                          |
| [docs/rules](https://github.com/loadwise-dev/loadwise/tree/main/docs/rules)                   | One page per rule, grouped by checker. `npm run docs:rules` regenerates the indexes.    |
| [bench/holdout](https://github.com/loadwise-dev/loadwise/blob/main/bench/holdout/README.md)   | Reviewed upstream locations and how to refresh them.                                    |
| [bench/evidence](https://github.com/loadwise-dev/loadwise/blob/main/bench/evidence/README.md) | Migration, API contract and query plan fixtures.                                        |

## Source

| Path                                                                                                                                                   | Holds                                                                                                                                  |
| ------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| [`bin/loadwise.ts`](https://github.com/loadwise-dev/loadwise/blob/main/bin/loadwise.ts)                                                                | CLI entry point: top-level usage, `--version`, crash reporting and the Node heap limit.                                                |
| [`bin/go-check.ts`](https://github.com/loadwise-dev/loadwise/blob/main/bin/go-check.ts)                                                                | Starts the Go engine for `check` and the checkers before the CLI loads any command.                                                    |
| [`lib/shared/cli-dispatch.ts`](https://github.com/loadwise-dev/loadwise/blob/main/lib/shared/cli-dispatch.ts)                                          | Routes the remaining commands, such as `fix`, `--watch` and the checker subcommands, loaded on demand.                                 |
| [`bin/github-action.ts`](https://github.com/loadwise-dev/loadwise/blob/main/bin/github-action.ts)                                                      | The `action.yml` runner, including coverage, exit status, job summaries and SARIF.                                                     |
| [`lib/shared/node-scan.ts`](https://github.com/loadwise-dev/loadwise/blob/main/lib/shared/node-scan.ts), `types/scan.d.ts`                             | Node `scan()` entry point and public result types.                                                                                     |
| `engine/internal/rules/<checker>/`                                                                                                                     | Detection rules in Go, one package per topic, for `perf`, `rel`, `maint`, `sec` and `a11y`. Tests sit next to the code.                |
| `engine/internal/finish/sitefix/`                                                                                                                      | The builders of the automatic edits, in Go.                                                                                            |
| `engine/internal/analyzers/`, `engine/internal/shared/`                                                                                                | Analysis shared by the rules.                                                                                                          |
| `lib/performance/`, `lib/security/`                                                                                                                    | The commands that stay in TypeScript: `perf db`, traces, plans, `sec deps` and the polyglot commands.                                  |
| `lib/shared/rules/`                                                                                                                                    | Rule ids, impact levels and descriptions, per checker.                                                                                 |
| [`lib/shared/system/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/shared/system)                                                           | Finding and running the engine binary, Git, file and process helpers.                                                                  |
| [`lib/shared/fix/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/shared/fix)                                                                 | `loadwise fix`: selection, scope checks, previews, safety and type checks, patches, history and reversal. The engine builds the edits. |
| [`lib/shared/reporting/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/shared/reporting), `lib/shared/formats/`                              | Checker orchestration, report validation, confidence explanations, text and `--format` output.                                         |
| [`lib/shared/agent/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/shared/agent)                                                             | `loadwise agent`: init, instructions, MCP server, pending reports, history and `verify`.                                               |
| [`lib/editor/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/editor)                                                                         | The `loadwise lsp` server, workspace diagnostics, shared markup scans and rule examples for hovers.                                    |
| [`engine/`](https://github.com/loadwise-dev/loadwise/tree/main/engine)                                                                                 | The Go scan engine: planning, rules, fixes and reports. See its README for the layout and the compiler pin.                            |
| [`polyglot/`](https://github.com/loadwise-dev/loadwise/tree/main/polyglot)                                                                             | ast-grep rules for Python, Go, Java and the other non-JS languages.                                                                    |
| [`schema/`](https://github.com/loadwise-dev/loadwise/tree/main/schema)                                                                                 | JSON Schemas for configuration, individual and combined checks, fix reports, Node scan results and agent outcomes.                     |
| [`editor/`](https://github.com/loadwise-dev/loadwise/tree/main/editor)                                                                                 | The VS Code-compatible extension package (VSIX).                                                                                       |
| [`integrations/`](https://github.com/loadwise-dev/loadwise/tree/main/integrations)                                                                     | Zed, Sublime Text and Eclipse clients.                                                                                                 |
| [`agent/hooks/`](https://github.com/loadwise-dev/loadwise/tree/main/agent/hooks), [`hooks/`](https://github.com/loadwise-dev/loadwise/tree/main/hooks) | The after-edit hook that `agent init` registers, and this repository's own pre-commit hook.                                            |
| [`scripts/`](https://github.com/loadwise-dev/loadwise/tree/main/scripts)                                                                               | Test runner (`run-tests.ts`, `test-files.ts`), rule docs, rule scaffold, changelog, corpus scoring and self-scan config.               |
| [`scripts/go-engine/`](https://github.com/loadwise-dev/loadwise/tree/main/scripts/go-engine)                                                           | Build the engine binaries, pack the platform packages and record their SHA-256 pins.                                                   |

## Tests, fixtures and benchmarks

| Path                                                                                   | Holds                                                                                                                                |
| -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `test/<checker>/`                                                                      | TypeScript unit and CLI tests, by checker and topic. Most fixtures are inline source strings in the test. Go tests sit in `engine/`. |
| `test/performance/fixtures/`, `test/shared/fixtures/`                                  | Fixture projects and shared fix-verification cases.                                                                                  |
| [`examples/`](https://github.com/loadwise-dev/loadwise/tree/main/examples)             | Small published examples with a finding and a clean control for each checker.                                                        |
| [`bench/recall/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/recall)     | Known bugs: `manifest.json` names the rule, file and line each case in `cases/<id>/` must report. `npm run bench:recall`             |
| [`bench/holdout/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/holdout)   | Reviewed locations in pinned upstream files. `npm run bench:holdout -- --strict`                                                     |
| [`bench/corpus/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/corpus)     | Manifest of pinned projects, review labels and the scorecard. `npm run bench:corpus` scans or replays reports.                       |
| [`bench/evidence/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/evidence) | Migrations, API contracts and query plans. `npm run bench:evidence`                                                                  |
| `bench/scanner.ts`, `bench/traces.ts`, `bench/patterns.ts`                             | Speed benchmarks. `npm run bench:scan`, `bench:traces` and `bench:patterns`.                                                         |
| `bench/incremental.ts`                                                                 | Compare changed-line results and repeated scans with clean scans after edits. `npm run bench:incremental`                            |

## Docs

`README.md` and `CONTRIBUTING.md` are the sources for the guide pages in `docs/*.mdx` and `docs/checkers/*.mdx`; change both together. Rule pages live in `docs/rules/<checker>/<rule-id>.md`. The [Docs site section](https://github.com/loadwise-dev/loadwise/blob/main/CONTRIBUTING.md#docs-site) of CONTRIBUTING.md covers the generated parts.
