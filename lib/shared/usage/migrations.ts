const DEFAULT_BASELINE_NAME = 'loadwise.migrations-baseline.json';

const migrationsUsage = `Usage:
  loadwise rel migrations [paths...] [--changed-since <git-ref>] [--baseline <file>] [--write-baseline] [--dialect postgres|mysql|sqlite|sqlserver] [--json] [--all-findings] [--ignore rule-id] [--min-impact low|medium|high|critical]

With no paths, find Prisma, Drizzle, TypeORM, Knex and Sequelize migrations under the current directory.
Only new migrations fail. --changed-since <ref> enforces files added or modified since the merge base of <ref> and HEAD, plus untracked files.
Otherwise ${DEFAULT_BASELINE_NAME} in the current directory (or --baseline <file>) lists accepted migrations; --write-baseline writes it.
Findings in other migrations are contextual: counted, listed with --all-findings (alias --include-contextual), never exit 1.
--min-impact reports only findings at that impact level or above; the rest do not count toward the exit code.
Migration checks read files only and never connect to a database.
Exit codes: 0 passed, 1 findings in enforced migrations, 2 invalid input or configuration.`;

export { DEFAULT_BASELINE_NAME, migrationsUsage };
