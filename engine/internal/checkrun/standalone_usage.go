// The usage texts of the TypeScript checkers, copied word for word; TestStandaloneUsage keeps them the same.

package checkrun

// standaloneUsage is what --help prints for each standalone checker.
var standaloneUsage = map[string]string{
	"perf": `Usage:
  loadwise perf [-p <project> | <files...>] [options]
  loadwise perf --watch [-p <project>]

Specialist commands
  loadwise perf db [options]               Inspect a live database
  loadwise perf traces <trace.json>        Find repeated queries in a trace export
  loadwise perf plan <explain.json>        Inspect a query plan
  loadwise perf polyglot <paths...>        Check non-JavaScript source files
  loadwise perf agent init [options]       Set up a coding agent
Run loadwise perf <command> --help for specialist command options.

Source scan options
  -p <project>  --workspace <name|path>  --engine <auto|native|js|go>  --concurrency <n|auto|off>
  --loadwise-config <file>  --policy <file>  --schema snapshot.json
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

With no arguments, check tsconfig.json or jsconfig.json in the current directory.
In a monorepo root without one, every workspace package (package.json "workspaces", pnpm-workspace.yaml or lerna.json) with its own tsconfig.json or jsconfig.json is checked in one report; --workspace limits it to the named packages or folders.
A loadwise.config.json beside the selected config (or in the working directory for explicit files) supplies the query policy in its "performance" section; --policy names a policy file instead. Its ignore, rules and overrides filter the findings; --loadwise-config names another file.
--fix shows each available code fix and asks before applying it; --fix --yes applies eligible fixes without asking.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's formatter; --no-comments and --no-format turn these off.
Every finding has a stable id (shown as #id); a failed --only id exits 2.
--write-baseline records the current findings in loadwise-baseline.json (or the given file); --baseline hides them so only new findings are reported and reports how many were hidden.
The baseline file has one section per checker, shared with loadwise maint and loadwise check; entries are matched by rule, file and flagged code, not line number.
--staged and --changed-since report only findings on lines changed in the git index or since the point where the current branch left a ref, with a fix and a dismiss command per finding.
agent init writes one block of instructions for AI coding agents, covering every checker, into AGENTS.md and imports it from CLAUDE.md. With loadwise installed in the project, it also registers the after-edit hook and the MCP server for each detected AI coding tool; --tools adds tools without a project folder, --global adds global-only configurations, --no-edit-hooks and --no-mcp skip them, --edit-hooks off and --mcp off remove them.
agent init --hook installs one git pre-commit hook that runs ` + "`" + `loadwise check --staged` + "`" + `: block fails the commit on findings, warn only prints them, off removes the hook. --hook alone means warn.
Source checks count lower-confidence findings without listing them. --all-findings (alias --include-contextual) lists them after the default findings, with their review reasons.
Source checks use TypeScript 6 with --engine auto (the default) or --engine js.
--engine native requires TypeScript 7 (--native is an alias).
--engine go supports one-shot checks. Set LOADWISE_ENGINE_BINARY to use a custom Go binary.
--fail-on contract exits 1 only for contract rules; performance has none of its own.
--min-impact reports only findings at that impact level or above; the rest do not count toward the exit code.
--format sarif and github print the findings for GitHub code scanning and workflow annotations; --json is --format json.
--schema reads a snapshot written by db --schema-snapshot; it refines index checks with table sizes and measured round trips.
Migration and API contract checks moved to loadwise rel migrations and loadwise rel contracts; the perf names still work.
Only the db command connects to a database. Every other command works from files alone.
The traces command reads one OTLP, Jaeger, or Zipkin JSON export. Its threshold counts sibling DB spans.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input or configuration.`,
	"rel": `Usage:
  loadwise rel [-p <project> | <files...>] [options]

Specialist commands
  loadwise rel contracts [options]            Compare API contracts against a Git ref
  loadwise rel migrations [paths...] [options] Check database migrations
  loadwise rel polyglot <paths...>            Check Python, Go, Java, C#, Rust and Kotlin source files
Run loadwise rel <command> --help for specialist command options.

Source scan options
  -p <project>  --workspace <name|path>  --engine <auto|native|js>
  --loadwise-config <file>  --policy <file>  --schema <file>
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

The reliability checker finds code that fails at runtime or under concurrency: unhandled rejections, swallowed errors, races, missing timeouts and idempotency, transactions that escape their client, and unsafe migrations and API changes.
It shares the source check of loadwise perf: the same project discovery, policy, config, engines, baselines and fix flags apply, and ` + "`" + `loadwise check` + "`" + ` type-checks the project once for both.
Source checks use TypeScript 6 with --engine auto (the default) or --engine js. --engine native requires TypeScript 7 (--native is an alias).
A loadwise.config.json "rules" and "overrides" entry for a reliability rule applies here; findings live in the "reliability" section of the baseline file.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fail-on contract exits 1 only for pg-transaction-on-pool.
migrations reads migration files only; contracts compares the working tree with the merge base of a git ref.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input or configuration.`,
	"a11y": `Usage:
  loadwise a11y [-p <project> | <files...>] [options]

Scan options
  -p <project>  --workspace <name|path>  --engine <auto|native|js>
  --loadwise-config <file>  --ignore <rule-id>
  --staged | --changed-since <git-ref>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

The accessibility checker finds markup that people using screen readers, keyboards or zoom cannot use: images without alt text, unlabelled form controls, click handlers on non-interactive elements, invalid ARIA, missing page language and similar.
It reads JSX and inline Angular templates from the TypeScript program, and HTML (.html), Vue, Svelte, static Astro and Jinja HTML (.html.jinja, .html.jinja2, .html.j2 and their .htm forms) markup from project folders (ignored folders, build output and the config's "ignore" paths are left out). Name markup files on the command line to check just those.
It shares the source check of loadwise perf: the same project discovery, config, engines, baselines and fix flags apply, and ` + "`" + `loadwise check` + "`" + ` type-checks the project once for all of them.
Source checks use TypeScript 6 with --engine auto (the default) or --engine js. --engine native requires TypeScript 7 (--native is an alias).
A project without frontend sources is skipped by ` + "`" + `loadwise check` + "`" + ` with a note; ` + "`" + `loadwise a11y` + "`" + ` on one reports 0 findings.
A loadwise.config.json "rules" and "overrides" entry for an accessibility rule applies here; findings live in the "accessibility" section of the baseline file.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input or configuration.`,
	"sec": `Usage:
  loadwise sec [-p <project> | <files...>] [options]

Specialist commands
  loadwise sec deps --online [directory] [options]  Check lockfile advisories
  loadwise sec dockerfile <paths...> [options]       Check only the named Dockerfiles
  loadwise sec polyglot <paths...> [options]         Check non-JavaScript sources
Run loadwise sec <command> --help for specialist command options.

Source scan options
  -p <project>  --workspace <name|path>  --engine <auto|native|js>
  --loadwise-config <file>  --policy <file>  --online
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

With no arguments, check tsconfig.json or jsconfig.json in the current directory. File checks can run without either.
Security checks read the row-scope sections (prismaScopes, drizzleScopes, kyselyScopes, typeormScopes, sequelizeScopes, mongooseScopes, mongodbScopes, mikroOrmScopes and knexScopes) from the "performance" section of loadwise.config.json, or from the file named by --policy.
The "security.trustedBindings" config adds review guidance for matched imports on supported findings.
Source checks use TypeScript 6 (--engine auto and js). --engine native (alias --native) uses the TypeScript 7 native compiler, which can differ in coverage. Rules that need a package's types stay silent until it is installed; rules that recognise libraries by their imports work without node_modules.
The js-yaml-unsafe-schema rule requires the JS engine; until js-yaml is installed it reports only an explicit v4 js-yaml-js-types schema.
--fix shows each available code fix and asks before applying it; --fix --yes skips the ValidationPipe whitelist change.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's Prettier; --no-comments and --no-format turn these off.
--staged and --changed-since report only findings on lines changed in the git index or since the point where the current branch left a ref, with a fix and a dismiss command per finding.
--online also checks the lockfile's packages against the OSV vulnerability database (only names and versions are sent; see loadwise sec deps -h); without it dependency checks are skipped with a note.
--all-findings (alias --include-contextual) lists lower-confidence findings (test sources, reviewed lines) after the default findings, with their reasons.
--ignore accepts any loadwise rule id. --fail-on contract exits 1 only for contract rules; no security rule is one yet.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input, configuration or incomplete coverage.`,
	"maint": `Usage:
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
--fix shows each available code fix and asks before applying it; --fix --yes applies every one without asking.
If a selected fix can no longer be applied, the command exits 2. Rerun the scan to refresh the fixes.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's Prettier; --no-comments and --no-format turn these off.
Every finding has a stable id (shown as #id); a failed --only id exits 2.
Changed-lines mode: --staged reports only findings on lines added or changed in the git index; --changed-since <git-ref> does the same since the point where the current branch left that ref.
Only changed files are analysed there (duplicate-implementation and cycles through unchanged files are skipped unless many files changed, which runs the full scan), and --fail-on defaults to all.
agent init writes one block of instructions for AI coding agents, covering every checker, into AGENTS.md and imports it from CLAUDE.md. With loadwise installed in the project, it also registers the after-edit hook and the MCP server for each detected AI coding tool; --tools adds tools without a project folder, --global adds global-only configurations, --no-edit-hooks and --no-mcp skip them, --edit-hooks off and --mcp off remove them.
agent init --hook installs one git pre-commit hook that runs ` + "`" + `loadwise check --staged` + "`" + `: block fails the commit on findings, warn only prints them, off removes the hook. --hook alone means warn.
--write-baseline records the current findings in loadwise-baseline.json at the project root (or the given file); --baseline hides them so only new findings are reported and reports how many were hidden.
The baseline file has one section per checker, shared with loadwise perf and loadwise check; entries are matched by rule, file and flagged code, not line number.
Add "// loadwise-reviewed <rule-id> -- <reason>" on the line above a finding to mark it as reviewed.
--min-impact reports only findings at that impact level or above; the rest do not count toward the exit code.
By default, only declared folder or query contracts fail CI. Exit codes are 0, 1 (threshold met), 2 (invalid input).`,
}
