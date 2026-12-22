const securityUsage = `Usage:
  loadwise sec [-p <project> | <files...>] [options]

Specialist commands
  loadwise sec deps --online [directory] [options]  Check lockfile advisories
  loadwise sec dockerfile <paths...> [options]       Check only the named Dockerfiles
  loadwise sec polyglot <paths...> [options]         Check non-JavaScript sources
Run loadwise sec <command> --help for specialist command options.

Source scan options
  -p <project>  --workspace <name|path>  --engine <auto|go>
  --loadwise-config <file>  --policy <file>  --online
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

With no arguments, check tsconfig.json or jsconfig.json in the current directory. File checks can run without either.
Security checks read the row-scope sections (prismaScopes, drizzleScopes, kyselyScopes, typeormScopes, sequelizeScopes, mongooseScopes, mongodbScopes, mikroOrmScopes and knexScopes) from the "performance" section of loadwise.config.json, or from the file named by --policy.
The "security.trustedBindings" config adds review guidance for matched imports on supported findings.
Rules that need a package's types stay silent until it is installed; rules that recognise libraries by their imports work without node_modules.
The js-yaml-unsafe-schema rule goes by the installed js-yaml version; until js-yaml is installed it reports only an explicit v4 js-yaml-js-types schema.
--fix shows each available code fix and asks before applying it; --fix --yes skips the ValidationPipe whitelist change.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's Prettier; --no-comments and --no-format turn these off.
--staged and --changed-since report only findings on lines changed in the git index or since the point where the current branch left a ref, with a fix and a dismiss command per finding.
--online also checks the lockfile's packages against the OSV vulnerability database (only names and versions are sent; see loadwise sec deps -h); without it dependency checks are skipped with a note.
--all-findings (alias --include-contextual) lists lower-confidence findings (test sources, reviewed lines) after the default findings, with their reasons.
--ignore accepts any loadwise rule id. --fail-on contract exits 1 only for contract rules; no security rule is one yet.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input, configuration or incomplete coverage.`;

// `sec dockerfile` and `sec polyglot` share their options.
function specializedUsage(command: 'polyglot' | 'dockerfile'): string {
  const description =
    command === 'dockerfile'
      ? 'Checks only the named Dockerfiles.'
      : 'Checks non-JavaScript sources (Python, Go, Java, C#, Rust).';
  return `Usage:
  loadwise sec ${command} <paths...> [--format text|json|sarif|github] [--json] [--min-impact low|medium|high|critical] [--all-findings] [--loadwise-config <file>]

${description}
Exit codes: 0 passed, 1 findings, 2 invalid input or configuration.`;
}

export { securityUsage, specializedUsage };
