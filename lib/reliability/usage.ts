const reliabilityUsage = `Usage:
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
It shares the source check of loadwise perf: the same project discovery, policy, config, engines, baselines and fix flags apply, and \`loadwise check\` type-checks the project once for both.
Source checks use TypeScript 6 with --engine auto (the default) or --engine js. --engine native requires TypeScript 7 (--native is an alias).
A loadwise.config.json "rules" and "overrides" entry for a reliability rule applies here; findings live in the "reliability" section of the baseline file.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fail-on contract exits 1 only for pg-transaction-on-pool.
migrations reads migration files only; contracts compares the working tree with the merge base of a git ref.
loadwise perf --watch, used by the editor, also shows reliability findings.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input or configuration.`;

export { reliabilityUsage };
