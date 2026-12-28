// The `loadwise fix --help` text.
const fixUsage = `Usage: loadwise fix [--apply [--unsafe-fixes] | --all | --id <id> | --interactive | --handoff] [directory] [checkers...]

Preview automatic fixes by default. Repeat the scan scope on each command.
--id applies the selected fix even without --apply. Add --dry-run to preview it first.

Examples
  loadwise fix                                Preview every automatic fix
  loadwise fix --uncommitted                  Preview fixes for your local changes
  loadwise fix --uncommitted --apply          Apply automatic fixes only within those changes
  loadwise fix --only perf --id <id> --dry-run
                                              Preview one finding without applying it
  loadwise fix --apply --only perf --id <id>  Apply one previewed finding
  loadwise fix --apply --only perf            Apply the performance checker's automatic fixes
  loadwise fix --apply --unsafe-fixes         Also apply unsafe fixes after reviewing the preview
  loadwise fix --all --only perf,sec          Also apply review-marked edits eligible for bulk application
  loadwise fix --handoff                      Print a brief of manual findings for a coding agent
  loadwise fix --all-findings                 Also preview fixes of hidden and lower-confidence findings

Edit mode
  --apply, --yes                    Apply safe fixes only (behaviour-preserving). Unsafe fixes are listed with a count
  --unsafe-fixes                    With --apply, also apply unsafe fixes that may change behaviour (same selection as --all)
  --interactive                     Review and approve fixes one finding at a time in a terminal
  --all                             Apply generated fixes, including review-marked edits eligible for bulk application
                                    Edits marked requiresExplicitSelection need --id or individual interactive approval
  --id <id>                         Apply exactly the named findings, including review-marked edits
                                    (repeatable or comma-separated)
  --dry-run                         Show generated edits before project formatting, without writing files
  --reverse <run-id>                Preview undoing an opted-in run. Add --apply to confirm
  --polyglot-preview <sha256>       Review a single saved Python debugger finding, without writes

Scope
  [directory]                       Project folder (default: current folder). Use ./perf for a folder named like a checker
  --only <checkers>                 Select checkers by name. Spaces or commas separate multiple names
  --rule <id>                       Limit fixes to the named rule ID (repeatable). A rule hidden by default is scanned too
  --all-findings                    Also scan hidden rules and lower-confidence findings, each listed with its reason
                                    (alias: --include-contextual). Test sources, reviewed lines and saved verdicts
                                    are applied only by --id or individual approval. --id finds hidden ones without it
  --workspace <name|path>           Restrict edits to selected packages (repeatable)
  --uncommitted                     Limit edits to changes since HEAD, including untracked files
  --staged | --changed-since <ref>  Limit edits to changed lines
  --config <file>                   Read project settings from this file
  --recipe <name|file.cjs>          With --all, use verified-private-types or a trusted local fix recipe

Output and safety
  --json                            Print the preview or applied fix report as JSON
  --handoff                         Print a read-only Markdown brief for manual findings
  --review                          Save an applied fix report for a coding agent
  --patch                           Write a read-only Git patch to redirected stdout. Compare to an apply with the
                                    same options and --no-format
  --record-reversal                 Save original text spanning the first and last edits for reversal
  --no-verify-types                 Skip Layer-2 semantic type-check verification on modified TS files
  --no-comments                     Do not add the "// Loadwise <rule-id>: <why>" comment above each fixed statement
  --no-format                       Skip project formatting when applying edits

Checkers: performance (perf), reliability (rel), maintainability (maint), security (sec), accessibility (a11y).
Omit checker names to use the project's configured checkers.`;

export { fixUsage };
