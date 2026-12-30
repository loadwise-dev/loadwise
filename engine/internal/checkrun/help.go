package checkrun

// --help: the usage of `loadwise check`, checkUsage of bin/loadwise.ts.

const checkUsage = `Usage: loadwise check [directory] [options]

Scan the current directory or a project directory you supply.
Source files stay unchanged unless you apply fixes in --tui.

Examples
  loadwise check
  loadwise check --uncommitted
  loadwise check --only perf,rel
  loadwise check --changed-since origin/main --min-impact high

Scope and configuration
  --only <checkers>                 Run the listed checkers
  --skip <checkers>                 Run every other checker
  --workspace <name|path>           Scope the scan to a workspace (repeatable)
  --uncommitted                     Check staged, unstaged and untracked changes since HEAD
  --staged                          Check lines changed in the Git index
  --changed-since <git-ref>         Check lines changed since a Git ref
  --config <file>                   Use a different Loadwise configuration
  --concurrency <n|auto|off>        Scan independent TypeScript programs in parallel (default auto)
  --watch                           Refresh the selected checkers after saves and removals
  --online                          Query OSV with lockfile package names and versions

Reports and thresholds
  --json                            Output JSON grouped by checker, with _coverage for incomplete or inapplicable checks
                                    With --watch, print one JSON snapshot per line
  --format <format>                 text, json, sarif, github, gitlab, junit, checkstyle, markdown, html, compact, grouped, or editor
  --verbose                         Print full terminal output without automatic summary truncation
  --open                            Write the HTML report to a temp file and open it in the default browser
  --tui                             Browse findings, review diffs and apply selected fixes in the terminal
  --all-findings                    Also show lower-confidence findings, under their own heading (alias: --include-contextual)
  --confidence                      Add confidence, reasoning and verification guidance to check JSON
  --ignore <rule-id>                Hide findings for a rule (repeatable)
  --min-impact <level>              Select low, medium, high, or critical and above
  --fail-on <contract|all>          Override each checker's exit threshold
  --baseline [file]                 Report findings new since the baseline
  --write-baseline [file]           Record the current findings
  --report-unused-dismissals        Report unused loadwise-reviewed comments and dismissed.json entries (full scan)
  --review                          Save a structured report for agent review (defaults to JSON output)
  --report-crashes                  Opt in to reporting unexpected CLI errors

Use either --only or --skip with comma-separated checker names.
Checkers: perf, rel, maint, sec, a11y. Full names work too.
The default baseline path is loadwise-baseline.json.

Exit codes: 0 passed, 1 findings met the threshold, 2 a checker failed, a file was skipped, or the input was wrong.
A checker skipped because there is no tsconfig.json or jsconfig.json does not change the exit code.
Keep the same directory, checker selection and Git filters when previewing fixes.
Use loadwise fix --help for fix options.`
