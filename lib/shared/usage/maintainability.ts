const maintainabilityUsage = `Usage:
  loadwise maint [directory] [options]
  loadwise maint [directory] --graph <modules.json> [options]
  loadwise maint agent init [options]

Scan options
  --workspace <name|path>  --config <policy-file>  --loadwise-config <file>
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

A loadwise.config.json in the directory also applies: its "maintainability" section holds the policy (--config names a policy file instead), and its ignore, rules and overrides filter the findings; --loadwise-config names another file. --ignore drops a rule's findings.
The default directory is the current folder. Source mode discovers supported files.
Graph mode accepts project-relative files and dependency edges from any language.
Findings with a safe rewrite carry it as a diff, and as "fix" in --json output.
--fix asks before applying each fix. --fix --yes applies eligible fixes without asking and skips those requiring individual review.
If a selected fix can no longer be applied, the command exits 2. Rerun the scan to refresh the fixes.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's Prettier; --no-comments and --no-format turn these off.
Every finding has a stable id (shown as #id); a failed --only id exits 2.
Changed-lines mode: --staged reports only findings on lines added or changed in the git index; --changed-since <git-ref> does the same since the point where the current branch left that ref.
Only changed files are analysed there (duplicate-implementation and cycles through unchanged files are skipped unless many files changed, which runs the full scan), and --fail-on defaults to all.
agent init writes one block of instructions for AI coding agents, covering every checker, into AGENTS.md and imports it from CLAUDE.md. With loadwise installed in the project, it also registers the after-edit hook and the MCP server for each detected AI coding tool; --tools adds tools without a project folder, --global adds global-only configurations, --no-edit-hooks and --no-mcp skip them, --edit-hooks off and --mcp off remove them.
agent init --hook installs one git pre-commit hook that runs \`loadwise check --staged\`: block fails the commit on findings, warn only prints them, off removes the hook. --hook alone means warn.
--write-baseline records the current findings in loadwise-baseline.json at the project root (or the given file); --baseline hides them so only new findings are reported and reports how many were hidden.
The baseline file has one section per checker, shared with loadwise perf and loadwise check; entries are matched by rule, file and flagged code, not line number.
Add "// loadwise-reviewed <rule-id> -- <reason>" on the line above a finding to mark it as reviewed.
--min-impact reports only findings at that impact level or above; the rest do not count toward the exit code.
For full scans, only declared folder or query contracts fail CI by default. Rule severity overrides still apply.
Exit codes are 0, 1 (threshold met), 2 (invalid input, configuration error or incomplete scan).`;

export { maintainabilityUsage };
