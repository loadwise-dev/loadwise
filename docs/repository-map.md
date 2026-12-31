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

| Path                                                                                                                                                   | Holds                                                                                                                    |
| ------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------ |
| [`bin/loadwise.ts`](https://github.com/loadwise-dev/loadwise/blob/main/bin/loadwise.ts)                                                                | CLI entry point: `--version`, `perf db` and crash reporting.                                                             |
| [`bin/go-check.ts`](https://github.com/loadwise-dev/loadwise/blob/main/bin/go-check.ts)                                                                | Finds the Go engine and starts it for every other command.                                                               |
| [`engine/cmd/loadwise-engine/`](https://github.com/loadwise-dev/loadwise/tree/main/engine/cmd/loadwise-engine)                                         | The engine program: one file per command group registers its commands.                                                   |
| [`bin/github-action.ts`](https://github.com/loadwise-dev/loadwise/blob/main/bin/github-action.ts)                                                      | The `action.yml` runner, including coverage, exit status, job summaries and SARIF.                                       |
| [`lib/shared/node-scan.ts`](https://github.com/loadwise-dev/loadwise/blob/main/lib/shared/node-scan.ts), `types/scan.d.ts`                             | Node `scan()` entry point and public result types.                                                                       |
| `engine/internal/rules/<checker>/`                                                                                                                     | Detection rules in Go, one package per topic, for `perf`, `rel`, `maint`, `sec` and `a11y`. Tests sit next to the code.  |
| `engine/internal/finish/sitefix/`                                                                                                                      | The builders of the automatic edits, in Go.                                                                              |
| `engine/internal/analyzers/`, `engine/internal/shared/`                                                                                                | Analysis shared by the rules.                                                                                            |
| `lib/performance/`                                                                                                                                     | `perf db`, the one command that stays in TypeScript, because it uses the project's database drivers.                     |
| `engine/internal/ruledata/`                                                                                                                            | Rule ids, impact levels, descriptions and examples, per checker. `lib/shared/rules/` reads the same files.               |
| [`lib/shared/system/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/shared/system)                                                           | Finding and running the engine binary, Git, file and process helpers.                                                    |
| [`engine/internal/fix/`](https://github.com/loadwise-dev/loadwise/tree/main/engine/internal/fix), `engine/internal/fixhistory/`                        | `loadwise fix`: selection, scope checks, previews, safety and type checks, patches, history and reversal.                |
| [`lib/shared/reporting/`](https://github.com/loadwise-dev/loadwise/tree/main/lib/shared/reporting), `lib/shared/formats/`                              | What the GitHub Action and the Node API need to validate and print reports. The engine prints every other report.        |
| `engine/internal/agentinit/`, `agentcmd/`, `agentreview/`, `edithook/`                                                                                 | `loadwise agent`: init, instructions, MCP server, pending reports, history and `verify`, and the after-edit hook.        |
| [`engine/internal/editorserver/`](https://github.com/loadwise-dev/loadwise/tree/main/engine/internal/editorserver), `editorsetup/`                     | The `loadwise lsp` server, `loadwise editor setup` and `doctor`.                                                         |
| [`engine/`](https://github.com/loadwise-dev/loadwise/tree/main/engine)                                                                                 | The Go scan engine: planning, rules, fixes and reports. See its README for the layout and the compiler pin.              |
| [`polyglot/`](https://github.com/loadwise-dev/loadwise/tree/main/polyglot)                                                                             | ast-grep rules for Python, Go, Java and the other non-JS languages.                                                      |
| [`schema/`](https://github.com/loadwise-dev/loadwise/tree/main/schema)                                                                                 | JSON Schemas for configuration, individual and combined checks, fix reports, Node scan results and agent outcomes.       |
| [`editor/`](https://github.com/loadwise-dev/loadwise/tree/main/editor)                                                                                 | The VS Code-compatible extension package (VSIX).                                                                         |
| [`integrations/`](https://github.com/loadwise-dev/loadwise/tree/main/integrations)                                                                     | Zed, Sublime Text and Eclipse clients.                                                                                   |
| [`agent/hooks/`](https://github.com/loadwise-dev/loadwise/tree/main/agent/hooks), [`hooks/`](https://github.com/loadwise-dev/loadwise/tree/main/hooks) | The after-edit hook that `agent init` registers, and this repository's own pre-commit hook.                              |
| [`scripts/`](https://github.com/loadwise-dev/loadwise/tree/main/scripts)                                                                               | Test runner (`run-tests.ts`, `test-files.ts`), rule docs, rule scaffold, changelog, corpus scoring and self-scan config. |
| [`scripts/go-engine/`](https://github.com/loadwise-dev/loadwise/tree/main/scripts/go-engine)                                                           | Build the engine binaries, pack the platform packages and record their SHA-256 pins.                                     |

## Tests, fixtures and benchmarks

| Path                                                                                   | Holds                                                                                                                    |
| -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `test/<checker>/`                                                                      | TypeScript tests, by checker and topic; most run the real command. Go tests sit in `engine/`.                            |
| `test/performance/fixtures/`, `test/shared/fixtures/`                                  | Fixture projects and shared fix-verification cases.                                                                      |
| [`examples/`](https://github.com/loadwise-dev/loadwise/tree/main/examples)             | Small published examples with a finding and a clean control for each checker.                                            |
| [`bench/recall/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/recall)     | Known bugs: `manifest.json` names the rule, file and line each case in `cases/<id>/` must report. `npm run bench:recall` |
| [`bench/holdout/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/holdout)   | Reviewed locations in pinned upstream files. `npm run bench:holdout -- --strict`                                         |
| [`bench/corpus/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/corpus)     | Manifest of pinned projects, review labels and the scorecard. `npm run bench:corpus` scans or replays reports.           |
| [`bench/evidence/`](https://github.com/loadwise-dev/loadwise/tree/main/bench/evidence) | Migrations, API contracts and query plans. `npm run bench:evidence`                                                      |
| `bench/scanner.ts`, `bench/patterns.ts`                                                | Speed benchmarks. `npm run bench:scan` and `bench:patterns`.                                                             |
| `bench/incremental.ts`                                                                 | Compare changed-line results and repeated scans with clean scans after edits. `npm run bench:incremental`                |

## Docs

`README.md` and `CONTRIBUTING.md` are the sources for the guide pages in `docs/*.mdx` and `docs/checkers/*.mdx`; change both together. Rule pages live in `docs/rules/<checker>/<rule-id>.md`. The [Docs site section](https://github.com/loadwise-dev/loadwise/blob/main/CONTRIBUTING.md#docs-site) of CONTRIBUTING.md covers the generated parts.
