import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { execFileSync, spawn } from 'node:child_process';
import { describe, test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { localStatements } from '../../lib/performance/sql/local-statements.js';

const CLI = path.join(import.meta.dirname, '..', '..', 'lib', 'performance', 'migrations', 'cli.js');
const RUNNER = `import(require('node:url').pathToFileURL(${JSON.stringify(CLI)}).href).then((m) => m.run(process.argv.slice(1))).then((code) => { process.exitCode = code; });`;
// A database URL that cannot resolve: the checks must succeed without ever using it.
const SENTINEL_DATABASE_URL = 'postgres://sentinel:sentinel@sentinel.invalid:1/never';
const OLD_MIGRATION = 'prisma/migrations/20240101_init/migration.sql';
const NEW_MIGRATION = 'prisma/migrations/20240102_index/migration.sql';
const migrationCliTimeoutMs = 60_000;
const migrationTestConcurrency = 4;

function temporaryProject(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-migrations-cli-');
  write(root, 'package.json', '{"dependencies":{"@prisma/client":"6"}}');
  write(root, 'prisma/schema.prisma', '');
  write(root, 'prisma/migrations/migration_lock.toml', 'provider = "postgresql"\n');
  write(root, OLD_MIGRATION, "SET lock_timeout = '5s';\nALTER TABLE orders DROP COLUMN legacy;\n");
  return root;
}

function write(root: string, name: string, text: string) {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
}

// Asynchronous so the independent subtests below can run their CLI processes side by side.
function migrations(cwd: string, ...args: string[]) {
  return new Promise<{ code: number; stdout: string; stderr: string }>((resolve, reject) => {
    const child = spawn(process.execPath, ['-e', RUNNER, '--', ...args], {
      cwd,
      env: { ...process.env, DATABASE_URL: SENTINEL_DATABASE_URL },
      timeout: migrationCliTimeoutMs,
    });
    let stdout = '';
    let stderr = '';
    child.stdout.setEncoding('utf8').on('data', (chunk: string) => (stdout += chunk));
    child.stderr.setEncoding('utf8').on('data', (chunk: string) => (stderr += chunk));
    child.on('error', reject);
    child.on('close', (code, signal) => {
      if (code === null) {
        reject(new Error(`Migration CLI terminated with signal ${signal}.`));
        return;
      }
      resolve({ code, stdout, stderr });
    });
  });
}

// Bound the child CLI processes independently of the runner's concurrent test files.
describe('loadwise rel migrations', { concurrency: migrationTestConcurrency }, () => {
  test('a skipped provider name is printed without control characters', async (context) => {
    const root = temporaryProject(context);
    write(root, 'prisma/migrations/migration_lock.toml', 'provider = "mongo\u001b[2Jdb"\n');
    const result = await migrations(root, '--json');
    assert.match(result.stderr, /Skipped prisma mongo\uFFFD\[2Jdb migrations/);
    assert.ok(!result.stderr.includes('\u001b'));
  });

  test('a Postgres driver next to a SQLite driver is checked as Postgres with a note', async (context) => {
    const root = tempDirectory(context, 'loadwise-mixed-driver-migration-');
    write(root, 'package.json', '{"dependencies":{"knex":"3","pg":"8","sqlite3":"5"}}');
    write(root, 'migrations/1.sql', 'CREATE INDEX orders_user ON orders(user_id);\n');
    const result = await migrations(root, '--json');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map((finding) => finding.ruleId),
      ['migration-index-not-concurrent', 'migration-missing-lock-timeout'],
    );
    assert.match(result.stderr, /Checked migrations as postgres: .* Pass --dialect sqlite to check them as SQLite\./);
  });

  test('SQLite reports unprotected rebuilds and unsupported syntax without PostgreSQL lock findings', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-migration-');
    const files = ['01-fresh.sql', '02-destructive.sql', '03-safe.sql', '04-filtered.sql', '05-unsupported.sql'];
    write(
      root,
      files[0],
      'CREATE TABLE "Seed table" (id INTEGER PRIMARY KEY);\nCREATE INDEX seed_id ON "Seed table"(id);\n',
    );
    write(root, files[1], 'CREATE TABLE new_old (id INTEGER);\nDROP TABLE old;\nALTER TABLE new_old RENAME TO old;\n');
    write(
      root,
      files[2],
      [
        'PRAGMA foreign_keys = OFF;',
        'BEGIN IMMEDIATE;',
        'CREATE TABLE [new items] (id INTEGER PRIMARY KEY, value TEXT);',
        'INSERT INTO [new items] SELECT * FROM "items";',
        'DROP TABLE "items";',
        'ALTER TABLE [new items] RENAME TO "items";',
        'PRAGMA foreign_key_check;',
        'COMMIT;',
        'PRAGMA foreign_keys = ON;',
      ].join('\n'),
    );
    write(
      root,
      files[3],
      [
        'PRAGMA foreign_keys = OFF;',
        'BEGIN;',
        'CREATE TABLE copy (id INTEGER);',
        'INSERT INTO copy SELECT id FROM detail WHERE id > 0;',
        'DROP TABLE detail;',
        'ALTER TABLE copy RENAME TO detail;',
        'COMMIT;',
      ].join('\n'),
    );
    write(
      root,
      files[4],
      'ALTER TABLE orders ALTER COLUMN amount SET NOT NULL;\nCREATE INDEX CONCURRENTLY index_name ON orders (amount);\n',
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', ...files);
    assert.equal(result.code, 1, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.equal(report.scannedFiles, files.length);
    assert.deepEqual(
      report.findings.map(({ file, line, ruleId }: Finding) => [file, line, ruleId]),
      [
        ['02-destructive.sql', 2, 'migration-breaking-drop'],
        ['04-filtered.sql', 5, 'migration-breaking-drop'],
        ['05-unsupported.sql', 1, 'migration-unparsed'],
        ['05-unsupported.sql', 2, 'migration-unparsed'],
      ],
    );
  });

  test('SQLite rebuilds need a full copy and a complete foreign-key check sequence', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-rebuild-');
    const cases = [
      { name: 'enabled', before: ["PRAGMA foreign_keys = 'ON';"] },
      { name: 'unknown', before: [] },
      { name: 'inside', before: [], inside: ['PRAGMA foreign_keys = OFF;'] },
      {
        name: 're-enabled',
        before: ['PRAGMA foreign_keys = OFF;', 'PRAGMA foreign_keys = ON;'],
      },
      { name: 'literal', projection: 'NULL' },
      { name: 'current-time', projection: 'CURRENT_TIMESTAMP' },
      { name: 'partial', projection: '"null"' },
      { name: 'duplicate-destination', destination: ' (id, id)' },
      { name: 'reordered-destination', destination: ' (value, id)' },
      { name: 'no-check', check: [] },
      { name: 'scoped-check', check: ['PRAGMA foreign_key_check(original);'] },
      { name: 'no-restoration', after: [] },
      { name: 'restoration-inside', check: ['PRAGMA foreign_key_check;', 'PRAGMA foreign_keys = ON;'], after: [] },
      { name: 'disabled' },
      { name: 'quoted', before: ["PRAGMA foreign_keys('oFf');"], after: ["PRAGMA foreign_keys = 'ON';"] },
      { name: 'numeric', before: ['PRAGMA foreign_keys(0);'] },
    ];
    for (const {
      name,
      before = ['PRAGMA foreign_keys = OFF;'],
      inside = [],
      projection = '*',
      destination = '',
      check = ['PRAGMA foreign_key_check;'],
      after = ['PRAGMA foreign_keys = ON;'],
    } of cases) {
      write(
        root,
        `${name}.sql`,
        [
          ...before,
          'BEGIN;',
          ...inside,
          'CREATE TABLE replacement (id INTEGER, value TEXT);',
          `INSERT INTO replacement${destination} SELECT ${projection} FROM original;`,
          'DROP TABLE original;',
          'ALTER TABLE replacement RENAME TO original;',
          ...check,
          'COMMIT;',
          ...after,
        ].join('\n'),
      );
    }
    const result = await migrations(root, '--dialect', 'sqlite', '--json', ...cases.map(({ name }) => `${name}.sql`));
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ file, ruleId }) => [file, ruleId]).sort(),
      [
        'current-time',
        'duplicate-destination',
        'enabled',
        'inside',
        'literal',
        'no-check',
        'no-restoration',
        'partial',
        're-enabled',
        'reordered-destination',
        'restoration-inside',
        'scoped-check',
        'unknown',
      ].map((name) => [`${name}.sql`, 'migration-breaking-drop']),
    );
  });

  test('SQLite rebuilds generated by Prisma and drizzle-kit are contextual, not enforced', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-generated-rebuild-');
    const prisma = [
      '-- RedefineTables',
      'PRAGMA defer_foreign_keys=ON;',
      'PRAGMA foreign_keys=OFF;',
      'CREATE TABLE "new_User" (',
      '    "id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,',
      '    "email" TEXT NOT NULL,',
      '    "name" TEXT',
      ');',
      'INSERT INTO "new_User" ("email", "id", "name") SELECT "email", "id", "name" FROM "User";',
      'DROP TABLE "User";',
      'ALTER TABLE "new_User" RENAME TO "User";',
      'CREATE UNIQUE INDEX "User_email_key" ON "User"("email");',
      'PRAGMA foreign_keys=ON;',
      'PRAGMA defer_foreign_keys=OFF;',
      '',
    ].join('\n');
    const drizzle = [
      'PRAGMA foreign_keys=OFF;--> statement-breakpoint',
      'CREATE TABLE `__new_users` (',
      '\t`id` integer PRIMARY KEY NOT NULL,',
      '\t`name` text NOT NULL,',
      "\t`role` text DEFAULT 'member' NOT NULL",
      ');',
      '--> statement-breakpoint',
      'INSERT INTO `__new_users`("id", "name") SELECT "id", "name" FROM `users`;--> statement-breakpoint',
      'DROP TABLE `users`;--> statement-breakpoint',
      'ALTER TABLE `__new_users` RENAME TO `users`;--> statement-breakpoint',
      'PRAGMA foreign_keys=ON;',
      '',
    ].join('\n');
    const filtered = prisma.replace('FROM "User";', 'FROM "User" WHERE "id" > 0;');
    const mismatched = prisma.replace('SELECT "email", "id", "name"', 'SELECT "email", "name", "id"');
    write(root, 'prisma.sql', prisma);
    write(root, 'drizzle.sql', drizzle);
    write(root, 'filtered.sql', filtered);
    write(root, 'mismatched.sql', mismatched);
    const generated = await migrations(root, '--dialect', 'sqlite', '--json', 'prisma.sql', 'drizzle.sql');
    assert.equal(generated.code, 0, generated.stdout + generated.stderr);
    const listed = await migrations(
      root,
      '--dialect',
      'sqlite',
      '--json',
      '--include-contextual',
      'prisma.sql',
      'drizzle.sql',
    );
    const contextual: Finding[] = JSON.parse(listed.stdout).findings;
    assert.deepEqual(
      contextual.map(({ file, line, ruleId, contextualReason }) => [file, line, ruleId, Boolean(contextualReason)]),
      [
        ['prisma.sql', 10, 'migration-breaking-drop', true],
        ['drizzle.sql', 9, 'migration-breaking-drop', true],
      ],
    );
    const changed = await migrations(root, '--dialect', 'sqlite', '--json', 'filtered.sql', 'mismatched.sql');
    assert.equal(changed.code, 1, changed.stderr);
    assert.deepEqual(
      JSON.parse(changed.stdout).findings.map(({ file, line, ruleId }: Finding) => [file, line, ruleId]),
      [
        ['filtered.sql', 10, 'migration-breaking-drop'],
        ['mismatched.sql', 10, 'migration-breaking-drop'],
      ],
    );
  });

  test('SQLite reads past maintenance statements, views and trigger bodies', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-routine-');
    write(
      root,
      'routine.sql',
      [
        'PRAGMA journal_mode = WAL;',
        'PRAGMA user_version = 3;',
        'DROP INDEX "User_email_key";',
        'DROP INDEX IF EXISTS main.old_idx;',
        'CREATE VIEW active_users AS SELECT id FROM users WHERE active = 1;',
        'DROP VIEW IF EXISTS stale_users;',
        'VACUUM;',
        '',
      ].join('\n'),
    );
    write(
      root,
      'trigger.sql',
      [
        'CREATE TRIGGER count_orders AFTER INSERT ON orders BEGIN',
        '  UPDATE totals SET n = CASE WHEN n IS NULL THEN 1 ELSE n + 1 END;',
        'END;',
        'DROP TABLE users;',
        '',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'routine.sql', 'trigger.sql');
    assert.equal(result.code, 1, result.stderr);
    assert.deepEqual(
      JSON.parse(result.stdout).findings.map(({ file, line, ruleId }: Finding) => [file, line, ruleId]),
      [['trigger.sql', 4, 'migration-breaking-drop']],
    );
  });

  test('SQLite matches implicit creates to main-qualified drops and keeps other schemas separate', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-create-schema-');
    write(
      root,
      'schemas.sql',
      [
        'CREATE TABLE scratch (id INTEGER);',
        'DROP TABLE MAIN.scratch;',
        'DROP TABLE scratch;',
        'CREATE TABLE scoped (id INTEGER);',
        'DROP TABLE temp.scoped;',
        'DROP TABLE attached.scoped;',
        'DROP TABLE main.scoped;',
        'CREATE TABLE main.reverse (id INTEGER);',
        'DROP TABLE reverse;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'schemas.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, ruleId }) => [line, ruleId]),
      [3, 5, 6].map((line) => [line, 'migration-breaking-drop']),
    );
  });

  test('SQLite rebuilds compare resolved table identities across mixed qualifiers', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-rebuild-schemas-');
    const cases = [
      { file: 'mixed.sql', drop: 'MAIN.original' },
      { file: 'shadow.sql', drop: 'main.original', shadow: 'temp.original' },
    ];
    for (const { file, drop, shadow } of cases) {
      write(
        root,
        file,
        [
          ...(shadow ? [`CREATE TEMP TABLE ${shadow} (id INTEGER);`] : []),
          'PRAGMA foreign_keys = OFF;',
          'BEGIN;',
          'CREATE TABLE main.replacement (id INTEGER);',
          'INSERT INTO replacement SELECT * FROM original;',
          `DROP TABLE ${drop};`,
          'ALTER TABLE replacement RENAME TO original;',
          'PRAGMA foreign_key_check;',
          'COMMIT;',
          'PRAGMA foreign_keys = ON;',
        ].join('\n'),
      );
    }
    const result = await migrations(root, '--dialect', 'sqlite', '--json', ...cases.map(({ file }) => file));
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
      [['shadow.sql', 6, 'migration-breaking-drop']],
    );
  });

  test('SQLite resolves unqualified changes to a tracked temp table before main', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-temp-shadow-');
    write(
      root,
      'shadow.sql',
      [
        'CREATE TABLE temp.scratch (id INTEGER);',
        'CREATE TABLE scratch (id INTEGER);',
        'DROP TABLE scratch;',
        'DROP TABLE main.scratch;',
        'CREATE TABLE temp.entries (id INTEGER);',
        'CREATE TABLE entries (id INTEGER);',
        'ALTER TABLE entries RENAME TO moved_entries;',
        'DROP TABLE main.entries;',
        'DROP TABLE temp.moved_entries;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'shadow.sql');
    assert.equal(result.code, 0, result.stdout || result.stderr);
    assert.deepEqual(JSON.parse(result.stdout).findings, []);
  });

  test('SQLite tracks temp shadows without treating conditional creates as new tables', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-conditional-temp-');
    write(
      root,
      'conditional.sql',
      [
        'CREATE TABLE main.scratch (id INTEGER);',
        'CREATE TEMP TABLE IF NOT EXISTS scratch (id INTEGER);',
        'BEGIN;',
        'DROP TABLE scratch;',
        'ROLLBACK;',
        'DROP TABLE scratch;',
        'DROP TABLE scratch;',
        'CREATE TEMPORARY TABLE temporary (id INTEGER);',
        'DROP TABLE temporary;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'conditional.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, ruleId }) => [line, ruleId]),
      [[6, 'migration-breaking-drop']],
    );
  });

  test('SQLite treats a restored table as existing after a rebuild', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-rebuild-later-drop-');
    const rebuild = (copy: string, destructive: string) =>
      [
        'PRAGMA foreign_keys = OFF;',
        'BEGIN;',
        'CREATE TABLE replacement (id INTEGER);',
        copy,
        'DROP TABLE original;',
        'ALTER TABLE replacement RENAME TO original;',
        'PRAGMA foreign_key_check;',
        'COMMIT;',
        'PRAGMA foreign_keys = ON;',
        destructive,
      ].join('\n');
    write(root, 'drop.sql', rebuild('INSERT INTO replacement SELECT * FROM original;', 'DROP TABLE original;'));
    write(
      root,
      'rename.sql',
      rebuild('INSERT INTO replacement SELECT id FROM original;', 'ALTER TABLE original RENAME TO archived;'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'drop.sql', 'rename.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
      [
        ['drop.sql', 10, 'migration-breaking-drop'],
        ['rename.sql', 5, 'migration-breaking-drop'],
        ['rename.sql', 10, 'migration-breaking-rename'],
      ],
    );
  });

  test('SQLite unsupported savepoint rollback cannot leave stale creation evidence', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-savepoint-boundary-');
    write(
      root,
      'rollback.sql',
      [
        'BEGIN;',
        'SAVEPOINT before_replacement;',
        'DROP TABLE main.original;',
        'CREATE TABLE main.original (id INTEGER);',
        'ROLLBACK TO before_replacement;',
        'DROP TABLE main.original;',
        'COMMIT;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'rollback.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.ok(findings.some(({ line, ruleId }) => line === 5 && ruleId === 'migration-unparsed'));
    assert.ok(findings.some(({ line, ruleId }) => line === 6 && ruleId === 'migration-breaking-drop'));
  });

  test('SQLite savepoint rollback preserves tables created before the savepoint', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-savepoint-fresh-');
    write(
      root,
      'fresh.sql',
      [
        'CREATE TABLE main.scratch (id INTEGER);',
        'BEGIN;',
        'SAVEPOINT "Before Changes";',
        'DROP TABLE main.scratch;',
        'ROLLBACK TO SAVEPOINT "before changes";',
        'DROP TABLE main.scratch;',
        'ROLLBACK TRANSACTION TO "before changes";',
        'DROP TABLE main.scratch;',
        'RELEASE SAVEPOINT "before changes";',
        'COMMIT;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'fresh.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, ruleId }) => [line, ruleId]),
      [3, 5, 7, 9].map((line) => [line, 'migration-unparsed']),
    );
  });

  test('SQLite treats directly recreated existing names as existing tables', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-recreated-name-');
    write(
      root,
      'recreated.sql',
      [
        'DROP TABLE original;',
        'CREATE TABLE main.original (id INTEGER);',
        'ALTER TABLE original RENAME TO archived;',
        'DROP TABLE archived;',
        'CREATE TABLE new_only (id INTEGER);',
        'DROP TABLE new_only;',
        'CREATE TABLE main.new_only (id INTEGER);',
        'DROP TABLE new_only;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'recreated.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings
        .toSorted((first, second) => (first.line ?? 0) - (second.line ?? 0))
        .map(({ line, ruleId }) => [line, ruleId]),
      [
        [1, 'migration-breaking-drop'],
        [3, 'migration-breaking-rename'],
        [4, 'migration-breaking-drop'],
      ],
    );
  });

  test('SQLite clears reverted creation evidence after rolling back an outermost savepoint', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-outer-savepoint-');
    write(
      root,
      'rollback.sql',
      [
        'SAVEPOINT changes;',
        'ALTER TABLE main.original RENAME TO archived;',
        'CREATE TABLE main.original (id INTEGER);',
        'ROLLBACK;',
        'DROP TABLE main.original;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'rollback.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.ok(findings.some(({ line, ruleId }) => line === 5 && ruleId === 'migration-breaking-drop'));
  });

  test('SQLite restores table identities on rollback and keeps changes after commit', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-rollback-');
    const statements = [
      'CREATE TABLE scratch (id INTEGER);',
      'BEGIN;',
      'ALTER TABLE scratch RENAME TO moved_scratch;',
      'ALTER TABLE orders RENAME TO previous_orders;',
      'CREATE TABLE orders (id INTEGER);',
      'ROLLBACK;',
      'DROP TABLE scratch;',
      'DROP TABLE orders;',
      'BEGIN;',
      'CREATE TABLE pending (id INTEGER);',
      'COMMIT;',
      'DROP TABLE pending;',
    ];
    write(root, 'rollback.sql', statements.join('\n'));
    const result = await migrations(root, '--dialect', 'sqlite', '--json', 'rollback.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, ruleId }) => [line, ruleId]),
      [[8, 'migration-breaking-drop']],
    );
  });

  test('SQLite source migrations use driver hints and report their SQL location', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-code-migration-');
    write(root, 'package.json', '{"dependencies":{"better-sqlite3":"12","typeorm":"0.3"}}');
    write(
      root,
      'migrations/170001-DropOld.ts',
      [
        'export class DropOld170001 {',
        '  async up(queryRunner) {',
        "    await queryRunner.query('ALTER TABLE orders DROP COLUMN legacy;');",
        '  }',
        '}',
      ].join('\n'),
    );
    const result = await migrations(root, '--json');
    assert.equal(result.code, 1, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.deepEqual(
      report.findings.map(({ line, ruleId }: Finding) => [line, ruleId]),
      [[3, 'migration-breaking-drop']],
    );
  });

  test('configured SQLite migration bodies stay inside the selected roots after resolving links', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-contained-root-');
    const separate = tempDirectory(context, 'loadwise-sqlite-separate-root-');
    const fixture = path.join(separate, '01-example.sql');
    write(separate, '01-example.sql', 'DROP TABLE example;');
    fs.symlinkSync(separate, path.join(root, 'linked-migrations'), 'junction');
    write(root, 'drizzle.config.ts', "export default { dialect: 'sqlite', out: './linked-migrations' };");
    const automatic = await migrations(root, '--json');
    assert.equal(automatic.code, 0, automatic.stderr);
    assert.deepEqual(JSON.parse(automatic.stdout), { scannedFiles: 0, findings: [] });
    assert.match(automatic.stderr, /could not be resolved inside the selected roots/);

    for (const input of [fixture, separate]) {
      const explicit = await migrations(root, '--dialect', 'sqlite', '--json', input);
      assert.equal(explicit.code, 1, explicit.stderr);
      const report = JSON.parse(explicit.stdout);
      assert.equal(report.scannedFiles, 1);
      assert.deepEqual(
        report.findings.map(({ ruleId }: Finding) => ruleId),
        ['migration-breaking-drop'],
      );
    }
  });

  test('SQLite rebuilds with a conflict policy that can skip rows still report the original drop', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlite-conflict-');
    const file = 'rebuild.sql';
    write(
      root,
      file,
      [
        'PRAGMA foreign_keys = OFF;',
        'BEGIN;',
        'CREATE TABLE backup (value TEXT UNIQUE ON /* keep migration readable */ CONFLICT IGNORE);',
        'INSERT INTO backup SELECT * FROM original;',
        'DROP TABLE original;',
        'ALTER TABLE backup RENAME TO original;',
        'PRAGMA foreign_key_check;',
        'COMMIT;',
        'PRAGMA foreign_keys = ON;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlite', '--json', file);
    assert.equal(result.code, 1, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.deepEqual(
      report.findings.map(({ line, ruleId }: Finding) => [line, ruleId]),
      [[5, 'migration-breaking-drop']],
    );
  });

  test('SQL Server only flags known offline index builds on existing tables', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-migrations-');
    write(root, 'package.json', '{"dependencies":{"typeorm":"1","tedious":"1"}}');
    write(
      root,
      'migrations/001.sql',
      [
        'CREATE TABLE [dbo].[fresh] ([id] INT NOT NULL);',
        'GO',
        'CREATE INDEX [fresh_idx] ON [dbo].[fresh] ([id]);',
        'CREATE UNIQUE NONCLUSTERED INDEX [old_idx] ON [dbo].[orders] ([id]);',
        'CREATE INDEX [online_idx] ON [dbo].[orders] ([id]) WITH (ONLINE = ON);',
        'CREATE INDEX [offline_idx] ON [dbo].[orders] ([id]) WITH (ONLINE = OFF);',
        'CREATE SPATIAL INDEX [unknown] ON [dbo].[orders] ([location]);',
      ].join('\n'),
    );
    const { code, stdout, stderr } = await migrations(root, '--dialect', 'sqlserver', '--json');
    assert.equal(code, 1, stderr);
    const findings: Finding[] = JSON.parse(stdout).findings;
    assert.deepEqual(
      findings.map(({ ruleId, line }) => [ruleId, line]),
      [
        ['migration-sqlserver-offline-index', 4],
        ['migration-sqlserver-offline-index', 6],
      ],
    );
    assert.ok(findings.every(({ fix }) => fix === undefined));
    assert.deepEqual(JSON.parse((await migrations(root, '--json')).stdout).findings, findings);
  });

  test('inferred SQL Server migrations preserve selected-root containment', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-contained-root-');
    const separate = tempDirectory(context, 'loadwise-sqlserver-separate-root-');
    write(separate, '01-example.sql', 'CREATE INDEX example_idx ON dbo.example(id);');
    fs.symlinkSync(separate, path.join(root, 'linked-migrations'), 'junction');
    write(root, 'knexfile.js', "module.exports = { migrations: { directory: './linked-migrations' } };");
    write(root, 'package.json', '{"dependencies":{"mssql":"11"},"devDependencies":{"better-sqlite3":"12"}}');
    const automatic = await migrations(root, '--json');
    assert.equal(automatic.code, 0, automatic.stderr);
    assert.deepEqual(JSON.parse(automatic.stdout), { scannedFiles: 0, findings: [] });
    assert.match(automatic.stderr, /Skipped 1 SQL Server migration.*inside the selected roots/);
    const explicit = await migrations(root, '--dialect', 'sqlserver', '--json', separate);
    assert.equal(explicit.code, 1, explicit.stderr);
    const report = JSON.parse(explicit.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.deepEqual(
      report.findings.map(({ ruleId, line, column }: Finding) => [ruleId, line, column]),
      [['migration-sqlserver-offline-index', 1, 1]],
    );
  });

  test('SQL Server checks TypeORM literal index statements without parsing them as PostgreSQL', async (context) => {
    const root = tempDirectory(context, 'loadwise-typeorm-sqlserver-');
    write(root, 'package.json', '{"dependencies":{"typeorm":"1","tedious":"1"}}');
    write(
      root,
      'migrations/1712000000000-Index.ts',
      `
      import type { MigrationInterface, QueryRunner } from 'typeorm';
      export class Index1712000000000 implements MigrationInterface {
        async up(queryRunner: QueryRunner) {
          await queryRunner.createIndex('orders', new TableIndex({ name: 'builder_idx', columnNames: ['id'] }));
          await queryRunner.query('CREATE INDEX orders_idx ON [dbo].[orders] ([id]);');
          await queryRunner.query('CREATE INDEX orders_online ON [dbo].[orders] ([id]) WITH (ONLINE = ON);');
        }
        async down(queryRunner: QueryRunner) {}
      }
    `,
    );
    const result = await migrations(root, '--json');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      ['migration-sqlserver-offline-index'],
    );
    assert.match(findings[0].message, /orders_idx/);
  });

  test('a SQL Server metadata fallback keeps the previous SQLite read boundary', async (context) => {
    const root = tempDirectory(context, 'loadwise-migration-fallback-root-');
    const separate = tempDirectory(context, 'loadwise-migration-separate-root-');
    write(separate, '01-example.sql', 'CREATE INDEX example_idx ON example(id);');
    fs.symlinkSync(separate, path.join(root, 'linked-migrations'), 'junction');
    write(root, 'knexfile.js', "module.exports = { migrations: { directory: './linked-migrations' } };");
    write(root, 'package.json', '{"dependencies":{"mssql":"11"},"devDependencies":{"better-sqlite3":"12"}}');
    write(root, 'drizzle.config.ts', "export default { dialect: 'postgresql', out: './drizzle' };");
    write(root, 'drizzle/01-local.sql', 'SELECT 1;');

    const automatic = await migrations(root, '--json');
    assert.equal(automatic.code, 0, automatic.stderr);
    assert.deepEqual(JSON.parse(automatic.stdout), { scannedFiles: 1, findings: [] });
    assert.match(automatic.stderr, /Skipped 1 PostgreSQL migration.*inside the selected roots/);

    const explicit = await migrations(root, '--dialect', 'postgres', '--json', separate);
    assert.equal(explicit.code, 1, explicit.stderr);
    const report = JSON.parse(explicit.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.equal(report.findings[0].ruleId, 'migration-index-not-concurrent');

    write(root, 'package.json', '{"dependencies":{"pg":"8"}}');
    const postgres = await migrations(root, '--json');
    assert.equal(postgres.code, 1, postgres.stderr);
    assert.equal(JSON.parse(postgres.stdout).scannedFiles, 2);
  });

  test('SQL Server keeps default schema aliases contextual and module batches opaque', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-batches-');
    write(
      root,
      'mixed.sql',
      [
        'CREATE TABLE fresh (id INT);',
        'CREATE INDEX qualified ON dbo.fresh(id);',
        'CREATE /* outer /* nested comment */ still outer */ TABLE dbo.other (id INT);',
        'CREATE INDEX unqualified ON other(id);',
        'CREATE INDEX matching ON dbo.other(id);',
        'CREATE INDEX separate ON audit.other(id);',
        'GO',
        'CREATE OR ALTER /* comment */ PROCEDURE dbo.prepare_indexes AS',
        'BEGIN',
        '  CREATE INDEX first_idx ON dbo.orders(id);',
        '  CREATE INDEX second_idx ON dbo.orders(id);',
        'END;',
        'GO 2 -- finish procedure batch',
        'CREATE INDEX standalone ON dbo.orders(id);',
      ].join('\n'),
    );
    const scan = async (...options: string[]) =>
      migrations(root, '--dialect', 'sqlserver', '--json', ...options, 'mixed.sql');
    const summarize = ({ stdout }: Awaited<ReturnType<typeof migrations>>) => {
      const findings: Finding[] = JSON.parse(stdout).findings;
      return findings.map(({ ruleId, line, column, contextualReason }) => [
        ruleId,
        line,
        column,
        Boolean(contextualReason),
      ]);
    };
    const { code, stderr } = await scan();
    assert.equal(code, 1, stderr);
    const ruleId = 'migration-sqlserver-offline-index';
    assert.deepEqual(summarize(await scan()), [
      [ruleId, 6, 1, false],
      [ruleId, 14, 1, false],
    ]);
    assert.deepEqual(summarize(await scan('--include-contextual')), [
      [ruleId, 2, 1, true],
      [ruleId, 4, 1, true],
      [ruleId, 6, 1, false],
      [ruleId, 14, 1, false],
    ]);
  });

  test('SQL Server preserves bare BEGIN evidence and invalidates creation across database changes or rollback', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-context-');
    write(
      root,
      'context.sql',
      [
        'BEGIN',
        '  CREATE TABLE dbo.Fresh (id INT);',
        '  CREATE INDEX exact_idx ON dbo.Fresh(id);',
        '  CREATE INDEX folded_idx ON dbo.fresh(id);',
        '  CREATE INDEX separate_idx ON other.fresh(id);',
        'END;',
        'USE OtherDatabase;',
        'CREATE INDEX existing_idx ON dbo.Fresh(id);',
        'BEGIN TRANSACTION;',
        'DROP TABLE dbo.uncommitted;',
        'CREATE TABLE dbo.uncommitted (id INT);',
        'ROLLBACK TRANSACTION;',
        'CREATE INDEX restored_idx ON dbo.uncommitted(id);',
        'CREATE TABLE dbo.fresh_again (id INT);',
        'CREATE INDEX after_idx ON dbo.fresh_again(id);',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlserver', '--json', '--include-contextual', 'context.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ ruleId, line, column, contextualReason }) => [ruleId, line, column, Boolean(contextualReason)]),
      [
        ['migration-sqlserver-offline-index', 4, 3, true],
        ['migration-sqlserver-offline-index', 5, 3, false],
        ['migration-sqlserver-offline-index', 8, 1, false],
        ['migration-sqlserver-offline-index', 13, 1, false],
      ],
    );
    assert.match(findings[0].contextualReason ?? '', /collation/);
  });

  test('SQL Server preserves creations before the active savepoint or outer transaction', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-savepoints-');
    write(
      root,
      'context.sql',
      [
        'CREATE TABLE dbo.prior (id INT);',
        'BEGIN TRANSACTION;',
        'CREATE TABLE dbo.kept (id INT);',
        'SAVE TRANSACTION keep_table;',
        'CREATE TABLE dbo.latest (id INT);',
        'SAVE TRAN keep_table;',
        'CREATE TABLE dbo.undone (id INT);',
        'ROLLBACK TRANSACTION keep_table;',
        'CREATE INDEX kept_idx ON dbo.kept(id);',
        'CREATE INDEX latest_idx ON dbo.latest(id);',
        'CREATE INDEX missing_idx ON dbo.undone(id);',
        'BEGIN TRAN inner_scope;',
        'COMMIT TRAN inner_scope;',
        'ROLLBACK TRANSACTION;',
        'CREATE INDEX prior_idx ON dbo.prior(id);',
        'CREATE INDEX restored_idx ON dbo.kept(id);',
        'BEGIN /* header comment */ TRANSACTION',
        'CREATE TABLE dbo.fresh (id INT);',
        'COMMIT;',
        'BEGIN',
        '  CREATE INDEX fresh_idx ON dbo.fresh(id);',
        '  CREATE INDEX orders_idx ON dbo.orders(id);',
        'END;',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlserver', '--json', '--include-contextual', 'context.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, contextualReason }) => [line, contextualReason]),
      [
        [11, undefined],
        [16, undefined],
        [22, undefined],
      ],
    );
  });

  test('SQL Server keeps earlier creations after a CATCH rollback of a committed TRY transaction', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-catch-rollback-');
    write(
      root,
      'catch.sql',
      [
        'CREATE TABLE dbo.fresh (id INT);',
        'BEGIN TRY',
        '  BEGIN TRANSACTION;',
        '  INSERT INTO dbo.fresh VALUES (1);',
        '  COMMIT TRANSACTION;',
        'END TRY',
        'BEGIN CATCH',
        '  ROLLBACK TRANSACTION;',
        '  THROW;',
        'END CATCH',
        'CREATE INDEX fresh_idx ON dbo.fresh(id);',
        'CREATE INDEX orders_idx ON dbo.orders(id);',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlserver', '--json', '--include-contextual', 'catch.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ ruleId, line }) => [ruleId, line]),
      [['migration-sqlserver-offline-index', 12]],
    );
  });

  test('SQL Server resolves qualified creation against known and unknown database context', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-databases-');
    write(
      root,
      'identity.sql',
      [
        'CREATE TABLE AppDb.dbo.unknown (id INT);',
        'CREATE INDEX maybe_idx ON dbo.unknown(id);',
        'USE AppDb;',
        'CREATE TABLE [AppDb].[dbo].[fresh] (id INT);',
        'CREATE INDEX fresh_idx ON dbo.fresh(id);',
        'CREATE INDEX other_idx ON OtherDb.dbo.fresh(id);',
        'CREATE TABLE dbo.local_table (id INT);',
        'CREATE INDEX exact_idx ON "AppDb".dbo.local_table(id);',
        'CREATE INDEX schema_idx ON AppDb.other.local_table(id);',
        'USE OtherDb;',
        'CREATE INDEX still_fresh_idx ON AppDb.dbo.fresh(id);',
        'CREATE INDEX other_db_idx ON dbo.fresh(id);',
        'USE Café;',
        'CREATE INDEX unicode_db_idx ON dbo.fresh(id);',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlserver', '--json', '--include-contextual', 'identity.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
      [
        [2, true],
        [6, false],
        [9, false],
        [12, false],
        [14, false],
      ],
    );
    assert.match(findings[0].contextualReason ?? '', /database/i);
  });

  test('SQL Server accepts Unicode identifiers and treats accent-only evidence as contextual', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-unicode-');
    write(
      root,
      'names.sql',
      [
        'USE CaféDb;',
        'CREATE TABLE CaféDb.Schéma.Café (id INT);',
        'CREATE INDEX exact_idx ON [Schéma].[Café](id);',
        'CREATE INDEX index_accent ON Schéma.Cafe(id);',
        'CREATE INDEX schema_accent ON Schema.Café(id);',
        'CREATE INDEX database_accent ON CafeDb.Schéma.Café(id);',
        'CREATE INDEX different_idx ON dbo.Orders(id);',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlserver', '--json', '--include-contextual', 'names.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
      [
        [4, true],
        [5, true],
        [6, true],
        [7, false],
      ],
    );
    assert.match(findings[0].contextualReason ?? '', /collation/);
  });

  test('SQL Server separates TRY and END headers without splitting CASE expressions', async (context) => {
    const root = tempDirectory(context, 'loadwise-sqlserver-blocks-');
    write(
      root,
      'blocks.sql',
      [
        'BEGIN TRY',
        '  CREATE TABLE dbo.fresh (id INT);',
        '  CREATE INDEX fresh_idx ON dbo.fresh(id);',
        '  CREATE INDEX existing_idx ON dbo.orders(id);',
        'END TRY',
        'BEGIN CATCH',
        '  CREATE INDEX recovered_idx ON dbo.fresh(id);',
        '  THROW;',
        'END CATCH',
        'BEGIN',
        '  SELECT CASE WHEN 1 = 1 THEN 1 ELSE 0 END;',
        'END',
        'CREATE TABLE dbo.after_block (id INT);',
        'CREATE INDEX after_idx ON dbo.after_block(id);',
        'CREATE INDEX another_idx ON dbo.orders(id);',
      ].join('\n'),
    );
    const result = await migrations(root, '--dialect', 'sqlserver', '--json', '--include-contextual', 'blocks.sql');
    assert.equal(result.code, 1, result.stderr);
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.deepEqual(
      findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
      [
        [4, false],
        [7, true],
        [15, false],
      ],
    );
    assert.deepEqual(
      localStatements('BEGIN SELECT CASE WHEN 1 = 1 THEN 1 ELSE 0 END; END SELECT 2;', true).map(({ code }) => code),
      ['BEGIN', 'SELECT CASE WHEN 1 = 1 THEN 1 ELSE 0 END', 'END', 'SELECT 2'],
    );
  });

  test('migration text reports sanitize file names and JSON preserves them', async (context) => {
    const root = temporaryProject(context);
    const file = 'prisma/migrations/20240102_\u007f/migration.sql';
    write(root, file, 'CREATE INDEX orders_id_idx ON orders (id);\n');
    const text = await migrations(root);
    assert.equal(text.code, 1);
    assert.ok(text.stdout.includes(file.replace('\u007f', '\uFFFD')));
    const json = await migrations(root, '--json');
    assert.ok(JSON.parse(json.stdout).findings.some((finding: Finding) => finding.file === file));
  });

  test('without a baseline every migration is enforced, with one stderr hint', async (context) => {
    const root = temporaryProject(context);
    const { code, stdout, stderr } = await migrations(root);
    assert.equal(code, 1);
    assert.match(
      stdout,
      /^prisma\/migrations\/20240101_init\/migration\.sql:2:\d+ \[migration-breaking-drop #[0-9a-f]{12}\] /m,
    );
    assert.match(stdout, /1 migration file\(s\) checked, 1 finding\(s\)\./);
    assert.equal(stderr.trim().split('\n').length, 1);
    assert.match(stderr, /All 1 migration file\(s\) are enforced\. Run `loadwise rel migrations --write-baseline`/);
  });

  test('--write-baseline accepts existing files; only new ones fail; old findings are contextual', async (context) => {
    const root = temporaryProject(context);
    const written = await migrations(root, '--write-baseline');
    assert.equal(written.code, 0);
    assert.match(written.stdout, /Wrote 1 migration file\(s\) to loadwise.migrations-baseline\.json\./);

    const accepted = await migrations(root);
    assert.equal(accepted.code, 0);
    assert.equal(accepted.stderr, '');
    assert.match(
      accepted.stdout,
      /0 finding\(s\)\.\n1 lower-confidence finding\(s\) hidden: add --all-findings to show them\.\n/,
    );

    write(root, NEW_MIGRATION, 'CREATE INDEX orders_id_idx ON orders (id);\n');
    const { code, stdout } = await migrations(root, '--json', '--include-contextual');
    assert.equal(code, 1);
    const result = JSON.parse(stdout);
    assert.equal(result.scannedFiles, 2);
    assert.equal(result.contextualFindingCount, 1);
    const byRule = Object.fromEntries(result.findings.map((finding: Finding) => [finding.ruleId, finding]));
    assert.equal(byRule['migration-breaking-drop'].contextualReason, 'Migration predates the baseline.');
    assert.equal(byRule['migration-index-not-concurrent'].file, NEW_MIGRATION);
    assert.equal(byRule['migration-index-not-concurrent'].contextualReason, undefined);
    assert.equal(typeof byRule['migration-index-not-concurrent'].example.after, 'string');

    const ignored = await migrations(
      root,
      '--ignore',
      'migration-index-not-concurrent',
      '--ignore',
      'migration-missing-lock-timeout',
    );
    assert.equal(ignored.code, 0);
  });

  test('explicit paths are checked without discovery', async (context) => {
    const root = temporaryProject(context);
    write(root, 'loose/add.sql', 'ALTER TABLE users ADD COLUMN state text NOT NULL;\n');
    const { code, stdout } = await migrations(root, 'loose/add.sql', '--dialect', 'postgres', '--json');
    assert.equal(code, 1);
    const result = JSON.parse(stdout);
    assert.equal(result.scannedFiles, 1);
    assert.ok(result.findings.some((finding: Finding) => finding.ruleId === 'migration-not-null-without-default'));
  });

  test('helper modules next to code migrations are neither counted nor baselined', async (context) => {
    const root = tempDirectory(context, 'loadwise-migrations-cli-');
    write(root, 'package.json', '{"dependencies":{"pg":"8","typeorm":"0.3"}}');
    write(
      root,
      'src/migrations/1700000000001-AddNote.ts',
      "export class AddNote1700000000001 { async up(queryRunner) { await queryRunner.query(\"SET lock_timeout = '5s'\"); await queryRunner.query('ALTER TABLE orders ADD COLUMN note text'); } }\n",
    );
    write(
      root,
      'src/migrations/support/lock-timeout.ts',
      'export async function withLockTimeout(queryRunner) { await queryRunner.query("SET lock_timeout = \'5s\'"); }\n',
    );
    const { stdout } = await migrations(root, '--json');
    assert.equal(JSON.parse(stdout).scannedFiles, 1);
    const written = await migrations(root, '--write-baseline');
    assert.match(written.stdout, /Wrote 1 migration file\(s\)/);
  });

  test('invalid input exits 2', async (context) => {
    const root = temporaryProject(context);
    const unknownRule = await migrations(root, '--ignore', 'no-such-rule');
    assert.equal(unknownRule.code, 2);
    assert.match(unknownRule.stderr, /Unknown migration rule: no-such-rule/);
    assert.equal((await migrations(root, '--dialect', 'turso')).code, 2);
    assert.equal((await migrations(root, '--baseline', 'missing.json')).code, 2);
    assert.equal((await migrations(root, '--write-baseline', '--changed-since', 'main')).code, 2);
    assert.equal((await migrations(root, '--unknown-flag')).code, 2);
  });

  test('--changed-since with an unresolvable ref exits 2 with the fetch hint', async (context) => {
    const root = temporaryProject(context);
    const git = (...args: string[]) =>
      execFileSync('git', ['-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', ...args], {
        cwd: root,
        stdio: 'ignore',
      });
    git('init', '-q', '-b', 'main');
    git('add', '.');
    git('commit', '-q', '-m', 'base');
    const missing = await migrations(root, '--changed-since', 'origin/main');
    assert.equal(missing.code, 2);
    assert.match(missing.stderr, /fetch full history/);
    assert.equal((await migrations(root, '--changed-since=--output=x')).code, 2);

    write(root, NEW_MIGRATION, "SET lock_timeout = '5s';\nDROP TABLE orders;\n");
    const { code, stdout } = await migrations(root, '--changed-since', 'main', '--json');
    assert.equal(code, 1);
    const result = JSON.parse(stdout);
    assert.deepEqual(
      result.findings.map((finding: Finding) => [finding.file, finding.ruleId]),
      [[NEW_MIGRATION, 'migration-breaking-drop']],
    );
    assert.equal(result.contextualFindingCount, 1);
  });

  test('--help prints usage and exits 0', async (context) => {
    const { code, stdout } = await migrations(temporaryProject(context), '--help');
    assert.equal(code, 0);
    assert.match(stdout, /^Usage:\n {2}loadwise rel migrations /);
  });
});
