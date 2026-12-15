import assert from 'node:assert/strict';
import fs from 'node:fs';
import { before, describe, test } from 'node:test';

import { extractCodeFile } from '../../lib/performance/migrations/extract-code.js';
import { extractSqlText, prepareDialect, sqlFileInTransaction } from '../../lib/performance/migrations/extract-sql.js';
import { annotateUnit } from '../../lib/performance/migrations/operations.js';
import { checkPostgresUnit, createPostgresRegistry } from '../../lib/performance/migrations/rules-postgres.js';
import { reasonOf } from '../types/finding-reason.js';
import type { MigrationFinding } from '../../lib/performance/types/migration-operations.js';
import { packagePath } from '../../lib/shared/package-root.js';

const fixture = (name: string) => fs.readFileSync(packagePath('test/performance/fixtures', 'migrations', name), 'utf8');

function checkSql(sql: string, framework = 'sql', registry = createPostgresRegistry()) {
  const { operations, statementCount } = extractSqlText(sql, { dialect: 'postgres', file: 'm.sql' });
  annotateUnit(operations, { inTransaction: sqlFileInTransaction(framework, statementCount), dialect: 'postgres' });
  return checkPostgresUnit({ file: 'm.sql', framework, dialect: 'postgres', operations }, registry);
}

function checkCode(text: string, file = 'migration.ts', registry = createPostgresRegistry()) {
  const { framework, units } = extractCodeFile(text, { file, dialect: 'postgres' });
  return units.flatMap((unit) => {
    annotateUnit(unit.operations, { inTransaction: unit.inTransaction, dialect: 'postgres' });
    return checkPostgresUnit({ file, framework, dialect: 'postgres', operations: unit.operations }, registry);
  });
}

const rules = (findings: MigrationFinding[]) => findings.map((finding: MigrationFinding) => finding.ruleId);
const only = (findings: MigrationFinding[], ruleId: string) =>
  findings.filter((finding: MigrationFinding) => finding.ruleId === ruleId);
const locations = (findings: MigrationFinding[]) => findings.map(({ line, column }) => [line, column]);
const withLockTimeout = (sql: string) => "SET lock_timeout = '5s';\n" + sql;

function assertFindingShape(finding: MigrationFinding) {
  assert.equal(typeof finding.message, 'string');
  assert.equal(typeof finding.suggestion, 'string');
  assert.equal(typeof finding.example.before, 'string');
  assert.equal(typeof finding.example.after, 'string');
}

describe('Postgres locking rules', () => {
  before(() => prepareDialect('postgres'));

  test('warns when LOCK TABLE takes ACCESS EXCLUSIVE on an existing relation', () => {
    const findings = checkSql(
      [
        'BEGIN;',
        'CREATE TABLE fresh (id int);',
        'LOCK TABLE fresh, app.orders IN ACCESS EXCLUSIVE MODE;',
        'LOCK TABLE app.orders IN ACCESS SHARE MODE;',
        'LOCK TABLE app.users;',
        'COMMIT;',
      ].join('\n'),
    );
    const warnings = only(findings, 'migration-table-access-exclusive-lock');
    assert.deepEqual(
      warnings.map(({ line }) => line),
      [3, 5],
    );
    assert.match(warnings[0].message, /"app"\."orders".*ACCESS EXCLUSIVE.*reads and writes/);
    assert.match(warnings[1].message, /"app"\."users"/);
  });

  test('LOCK TABLE exempts only a table created in its current transaction', () => {
    const warnings = only(
      checkSql(
        [
          'BEGIN;',
          'CREATE TABLE published (id int);',
          'COMMIT;',
          'BEGIN;',
          'CREATE TABLE fresh (id int);',
          'ALTER TABLE fresh RENAME TO pending;',
          'LOCK TABLE published IN ACCESS EXCLUSIVE MODE;',
          'LOCK TABLE pending IN ACCESS EXCLUSIVE MODE;',
          'COMMIT;',
        ].join('\n'),
      ),
      'migration-table-access-exclusive-lock',
    );
    assert.deepEqual(
      warnings.map(({ line }) => line),
      [7],
    );
  });

  test('LOCK TABLE traces new tables through rolled-back search_path changes only', () => {
    const findings = (afterSetting: string) =>
      only(
        checkSql(
          [
            'BEGIN;',
            'CREATE TABLE fresh (id int);',
            'SAVEPOINT before_setting;',
            'SET LOCAL search_path = staging;',
            afterSetting,
            'LOCK TABLE fresh;',
            'COMMIT;',
          ].join('\n'),
        ),
        'migration-table-access-exclusive-lock',
      );
    assert.deepEqual(findings('ROLLBACK TO before_setting;'), []);
    assert.deepEqual(locations(findings('RELEASE before_setting;')), [[6, 1]]);
  });

  test('LOCK TABLE preserves proven creation through CREATE TABLE IF NOT EXISTS', () => {
    const findings = (earlier: string) =>
      only(
        checkSql(
          ['BEGIN;', earlier, 'CREATE TABLE IF NOT EXISTS fresh (id int);', 'LOCK TABLE fresh;', 'COMMIT;'].join('\n'),
        ),
        'migration-table-access-exclusive-lock',
      );
    assert.deepEqual(findings('CREATE TABLE fresh (id int);'), []);
    assert.deepEqual(locations(findings('')), [[4, 1]]);
  });

  test('LOCK TABLE invalidates creation proof after a possible alias is dropped', () => {
    const findings = (end: string) =>
      only(
        checkSql(
          [
            'BEGIN;',
            'SET LOCAL search_path = staging, public;',
            'CREATE TABLE orders (id int);',
            'SAVEPOINT before_drop;',
            'DROP TABLE staging.orders;',
            end,
            'LOCK TABLE orders;',
            'COMMIT;',
          ].join('\n'),
        ),
        'migration-table-access-exclusive-lock',
      );
    assert.deepEqual(locations(findings('RELEASE before_drop;')), [[7, 1]]);
    assert.deepEqual(findings('ROLLBACK TO before_drop;'), []);
  });

  test('LOCK TABLE accounts for schema moves and skips the timeout warning for NOWAIT', () => {
    const findings = checkSql(
      [
        'BEGIN;',
        'CREATE TABLE staging.orders (id int);',
        'ALTER TABLE staging.orders SET SCHEMA archive;',
        'ALTER TABLE public.orders SET SCHEMA staging;',
        'LOCK TABLE staging.orders IN ACCESS EXCLUSIVE MODE NOWAIT;',
        'LOCK TABLE public.customers IN ACCESS EXCLUSIVE MODE;',
        'COMMIT;',
      ].join('\n'),
    );
    assert.deepEqual(locations(only(findings, 'migration-table-access-exclusive-lock')), [
      [5, 1],
      [6, 1],
    ]);
    assert.deepEqual(locations(only(findings, 'migration-missing-lock-timeout')), [[6, 1]]);
    assert.deepEqual(
      only(
        checkSql(
          [
            'BEGIN;',
            'CREATE TABLE staging.fresh (id int);',
            'ALTER TABLE staging.fresh SET SCHEMA archive;',
            'LOCK TABLE archive.fresh;',
            'COMMIT;',
          ].join('\n'),
        ),
        'migration-table-access-exclusive-lock',
      ),
      [],
    );
  });

  test('recursive LOCK TABLE may reach existing descendants attached to a new parent', () => {
    for (const { createParent, attach } of [
      {
        createParent: 'CREATE TABLE app.parent (id int);',
        attach: 'ALTER TABLE app.child INHERIT app.parent;',
      },
      {
        createParent: 'CREATE TABLE app.parent (id int) PARTITION BY RANGE (id);',
        attach: 'ALTER TABLE app.parent ATTACH PARTITION app.child FOR VALUES FROM (0) TO (100);',
      },
    ]) {
      const warnings = only(
        checkSql(
          ['BEGIN;', createParent, attach, 'LOCK TABLE ONLY app.parent;', 'LOCK TABLE app.parent;', 'COMMIT;'].join(
            '\n',
          ),
        ),
        'migration-table-access-exclusive-lock',
      );
      assert.deepEqual(locations(warnings), [[5, 1]]);
      assert.match(warnings[0].message, /descendants/);
    }
  });

  test('recursive LOCK TABLE exempts descendants proven new when attached', () => {
    for (const { createParent, attach } of [
      {
        createParent: 'CREATE TABLE app.parent (id int);',
        attach: 'ALTER TABLE app.child INHERIT app.parent;',
      },
      {
        createParent: 'CREATE TABLE app.parent (id int) PARTITION BY RANGE (id);',
        attach: 'ALTER TABLE app.parent ATTACH PARTITION app.child FOR VALUES FROM (0) TO (100);',
      },
    ]) {
      const warnings = (finish: string) =>
        only(
          checkSql(
            [
              'BEGIN;',
              createParent,
              'SAVEPOINT before_child;',
              'CREATE TABLE app.child (id int);',
              finish,
              attach,
              'LOCK TABLE app.parent;',
              'COMMIT;',
            ].join('\n'),
          ),
          'migration-table-access-exclusive-lock',
        );
      assert.deepEqual(warnings('RELEASE before_child;'), []);
      assert.deepEqual(locations(warnings('ROLLBACK TO before_child;')), [[7, 1]]);
    }
    const nested = only(
      checkSql(
        [
          'BEGIN;',
          'CREATE TABLE app.parent (id int);',
          'CREATE TABLE app.child (id int);',
          'ALTER TABLE app.existing INHERIT app.child;',
          'ALTER TABLE app.child INHERIT app.parent;',
          'LOCK TABLE app.parent;',
          'COMMIT;',
        ].join('\n'),
      ),
      'migration-table-access-exclusive-lock',
    );
    assert.deepEqual(locations(nested), [[6, 1]]);
  });

  test('recursive LOCK TABLE checks all known grandchildren at the lock point', () => {
    const attach = 'ALTER TABLE child INHERIT parent;';
    const attachGrandchild = 'ALTER TABLE grandchild INHERIT child;';
    const warnings = (createGrandchild: string, attachments = [attach, attachGrandchild]) =>
      only(
        checkSql(
          [
            'BEGIN;',
            'CREATE TABLE parent (id int);',
            'CREATE TABLE child (id int);',
            createGrandchild,
            ...attachments,
            'LOCK TABLE parent;',
            'COMMIT;',
          ].join('\n'),
        ),
        'migration-table-access-exclusive-lock',
      );
    assert.deepEqual(warnings('CREATE TABLE grandchild (id int);'), []);
    assert.deepEqual(warnings('CREATE TABLE grandchild (id int);', [attachGrandchild, attach]), []);
    assert.deepEqual(locations(warnings('-- Existing grandchild')), [[7, 1]]);
  });

  test('LOCK TABLE follows the current Knex connection and active intermediate savepoints', () => {
    const findings = checkCode(
      [
        'exports.config = { transaction: false };',
        'exports.up = async (knex) => {',
        '  await knex.transaction(async (trx) => {',
        "    await trx.raw('CREATE TABLE fresh (id int);');",
        '    await knex.transaction(async (otherTrx) => {',
        "      await otherTrx.raw('LOCK TABLE fresh;');",
        '    });',
        "    await trx.raw('LOCK TABLE fresh;');",
        '    await trx.transaction(async (innerTrx) => {',
        "      await innerTrx.raw('CREATE TABLE intermediate (id int);');",
        '      await innerTrx.transaction(async (deepTrx) => {',
        "        await deepTrx.raw('LOCK TABLE intermediate;');",
        '      });',
        '    });',
        '    await trx.transaction(async (siblingTrx) => {',
        "      await siblingTrx.raw('LOCK TABLE intermediate;');",
        '    });',
        '  });',
        '};',
      ].join('\n'),
      '20260101_setup.js',
    );
    assert.deepEqual(
      only(findings, 'migration-table-access-exclusive-lock').map(({ line }) => line),
      [6, 16],
    );
  });

  test('LOCK TABLE follows outer creation across non-replacing Knex savepoint changes', () => {
    const warnings = (change: string) =>
      only(
        checkCode(
          [
            'exports.config = { transaction: false };',
            'exports.up = async (knex) => {',
            '  await knex.transaction(async (trx) => {',
            "    await trx.raw('CREATE TABLE fresh (id int);');",
            `    await trx.transaction(async (innerTrx) => { await innerTrx.raw('${change}'); });`,
            "    await trx.raw('LOCK TABLE fresh;');",
            '  });',
            '};',
          ].join('\n'),
          '20260101_setup.js',
        ),
        'migration-table-access-exclusive-lock',
      );
    assert.deepEqual(warnings('ALTER TABLE fresh ADD COLUMN note text;'), []);
    assert.equal(warnings('ALTER TABLE fresh RENAME TO former;')[0]?.line, 6);
  });

  test('CREATE INDEX on an existing table without CONCURRENTLY, worded for Prisma', () => {
    const findings = checkSql(withLockTimeout('CREATE INDEX "order_created_idx" ON "Order" ("createdAt");'), 'prisma');
    const [finding] = only(findings, 'migration-index-not-concurrent');
    assertFindingShape(finding);
    assert.equal(finding.line, 2);
    assert.equal(
      finding.message,
      '`CREATE INDEX "order_created_idx"` on existing table `"Order"` blocks writes for the whole build. ' +
        'Use `CREATE INDEX CONCURRENTLY "order_created_idx" ON "Order" ("createdAt")` in a migration file containing ' +
        'only this statement, because Prisma runs a multi-statement file in one transaction. ' +
        'A failed concurrent build leaves an invalid index; drop it and retry.',
    );
    assert.equal(finding.example.after, 'CREATE INDEX CONCURRENTLY "order_created_idx" ON "Order" ("createdAt")');
  });

  test('CONCURRENTLY outside a transaction, on a new table and ON ONLY parents are silent', () => {
    assert.deepEqual(rules(checkSql('CREATE INDEX CONCURRENTLY i ON orders (a);', 'prisma')), []);
    assert.deepEqual(rules(checkSql('CREATE TABLE fresh (a int);\nCREATE INDEX i ON fresh (a);')), []);
    assert.deepEqual(rules(checkSql(withLockTimeout('CREATE INDEX i ON ONLY measurements (a);'))), []);
  });

  test('CONCURRENTLY inside a transaction fails at run time', () => {
    const prisma = checkSql(withLockTimeout('CREATE INDEX CONCURRENTLY i ON orders (a);'), 'prisma');
    assert.deepEqual(rules(prisma), ['migration-concurrent-in-transaction']);
    assert.match(prisma[0].message, /Move it to a migration file containing only this statement/);

    const explicit = checkSql('BEGIN;\nDROP INDEX CONCURRENTLY i;\nCOMMIT;\nDROP INDEX CONCURRENTLY j;');
    assert.deepEqual(rules(explicit), ['migration-concurrent-in-transaction']);
    assert.equal(explicit[0].line, 2);
    assert.match(explicit[0].message, /Move it after `COMMIT`/);

    const drizzle = checkSql('CREATE INDEX CONCURRENTLY i ON orders (a);', 'drizzle');
    assert.match(drizzle[0].message, /outside the Drizzle migrator/);
  });

  test('TypeORM: transaction = false allows CONCURRENTLY; the default transaction does not', () => {
    const migration = (transactionLine: string) => `
      export class AddIndex1 implements MigrationInterface {
        ${transactionLine}
        async up(queryRunner: QueryRunner) {
          await queryRunner.query("SET lock_timeout = '5s'");
          await queryRunner.query('CREATE INDEX CONCURRENTLY "i" ON "orders" ("a")');
        }
      }`;
    assert.deepEqual(rules(checkCode(migration('transaction = false;'))), []);
    const findings = checkCode(migration(''));
    assert.deepEqual(rules(findings), ['migration-concurrent-in-transaction']);
    assert.match(findings[0].message, /Set `transaction = false` on the migration class/);
  });

  test('builder indexes get framework fixes', () => {
    const sequelize = checkCode(
      "module.exports = { async up(queryInterface) { await queryInterface.sequelize.query(\"SET lock_timeout = '5s'\"); await queryInterface.addIndex('Reports', ['code']); } };",
      'm.cjs',
    );
    assert.deepEqual(rules(sequelize), ['migration-index-not-concurrent']);
    assert.match(
      sequelize[0].message,
      /Pass `\{ concurrently: true \}` to `queryInterface.addIndex\('Reports', \.\.\.\)`/,
    );
  });

  test('missing lock_timeout fires once per file, on the first lock-taking statement', () => {
    const findings = only(
      checkSql('CREATE TABLE fresh (a int);\nALTER TABLE orders ADD COLUMN note text;\nDROP INDEX j;'),
      'migration-missing-lock-timeout',
    );
    assert.equal(findings.length, 1);
    assert.equal(findings[0].line, 2);
    assertFindingShape(findings[0]);
    assert.match(findings[0].message, /Before the affected DDL, run `SET lock_timeout = '5s';`/);
    assert.equal(findings[0].example.after, "SET lock_timeout = '5s'; ALTER TABLE orders ADD COLUMN note text");
  });

  test('plain DROP INDEX blocks its table; the table comes from the migration that created the index', () => {
    const registry = createPostgresRegistry();
    checkSql(
      'CREATE TABLE orders (id int, status text);\nCREATE INDEX orders_status_idx ON orders (status);',
      'prisma',
      registry,
    );
    const findings = checkSql('DROP INDEX "orders_status_idx";\nDROP INDEX CONCURRENTLY other_idx;', 'sql', registry);
    const [dropped] = only(findings, 'migration-index-not-concurrent');
    assertFindingShape(dropped);
    assert.equal(dropped.line, 1);
    assert.match(
      dropped.message,
      /^`DROP INDEX "orders_status_idx"` takes an ACCESS EXCLUSIVE lock on existing table `orders`/,
    );
    assert.equal(dropped.example.after, 'DROP INDEX CONCURRENTLY "orders_status_idx"');
    const [lockTimeout] = only(findings, 'migration-missing-lock-timeout');
    assert.equal(lockTimeout.line, 1);
    assert.match(lockTimeout.message, /waits for a lock on `orders`/);
  });

  test('DROP INDEX of an index from outside the scanned history is reported against its table', () => {
    const findings = checkSql(withLockTimeout('DROP INDEX IF EXISTS legacy_idx;'));
    assert.deepEqual(rules(findings), ['migration-index-not-concurrent']);
    assert.match(findings[0].message, /lock on its table/);
  });

  test('DROP INDEX on a table or index created in the same migration is silent', () => {
    assert.deepEqual(
      rules(checkSql('CREATE TABLE fresh (a int);\nCREATE INDEX fresh_a ON fresh (a);\nDROP INDEX fresh_a;')),
      [],
    );
  });

  test('multi-index drops retain the exemption only when every target is proven new', () => {
    const fresh =
      'CREATE TABLE public.fresh (a int); CREATE INDEX i ON public.fresh (a); CREATE INDEX j ON public.fresh (a);';
    assert.deepEqual(rules(checkSql(`${fresh} DROP INDEX public.i, public.j;`)), []);
    const mixed = checkSql(`${fresh}\nDROP INDEX public.i, old.j;`);
    assert.deepEqual(rules(mixed), ['migration-index-not-concurrent', 'migration-missing-lock-timeout']);
    assert.deepEqual(
      mixed.map(({ line, column }) => [line, column]),
      [
        [2, 1],
        [2, 1],
      ],
    );
    // Without the actual search_path an unqualified reference cannot establish the same identity.
    assert.deepEqual(rules(checkSql(`${fresh} DROP INDEX i;`)), [
      'migration-index-not-concurrent',
      'migration-missing-lock-timeout',
    ]);
  });

  test('masrmart-style file with SET lock_timeout is silent for that rule', () => {
    const findings = checkSql(fixture('prisma-lock-timeout.sql'), 'prisma');
    assert.deepEqual(only(findings, 'migration-missing-lock-timeout'), []);
    assert.deepEqual(rules(findings), ['migration-index-not-concurrent']);
  });

  test('new-table suppression keeps qualified identifiers separate', () => {
    for (const [created, altered] of [
      ['staging.orders', 'public.orders'],
      ['"sales.eu".orders', 'sales."eu.orders"'],
      ['staging.orders', 'orders'],
    ]) {
      const create = `CREATE TABLE ${created} (old_val int);\n`;
      const findings = checkSql(`${create}ALTER TABLE ${altered} DROP COLUMN old_val;`);
      assert.deepEqual(rules(findings).sort(), ['migration-breaking-drop', 'migration-missing-lock-timeout']);
      assert.deepEqual(rules(checkSql(`${create}ALTER TABLE ${created} DROP COLUMN old_val;`)), []);
    }
  });

  test('schema-aware identity follows renames and keeps truncation local to the named table', () => {
    assert.deepEqual(
      rules(
        checkSql(
          'CREATE TABLE staging.orders (old_val int); ALTER TABLE staging.orders RENAME TO archive; ALTER TABLE staging.archive DROP COLUMN old_val;',
        ),
      ),
      [],
    );
    const recreatedWrongSchema = checkSql(
      withLockTimeout(
        'BEGIN; ALTER TABLE public.orders RENAME TO archive; CREATE TABLE staging.orders (old_val int); COMMIT;',
      ),
    );
    assert.equal(only(recreatedWrongSchema, 'migration-breaking-rename').length, 1);
    const add = 'ALTER TABLE public.orders ADD COLUMN email text NOT NULL;';
    assert.equal(
      only(
        checkSql(withLockTimeout(`BEGIN; TRUNCATE staging.orders; ${add} COMMIT;`)),
        'migration-not-null-without-default',
      ).length,
      1,
    );
    assert.equal(
      only(
        checkSql(withLockTimeout(`BEGIN; TRUNCATE public.orders; ${add} COMMIT;`)),
        'migration-not-null-without-default',
      ).length,
      0,
    );
    const changedSearchPath = checkSql(
      'CREATE TABLE orders (old_val int); SET search_path TO public; ALTER TABLE orders DROP COLUMN old_val;',
    );
    assert.equal(only(changedSearchPath, 'migration-breaking-drop').length, 1);
  });

  test('diagnostic SQL quotes each component of a PostgreSQL relation', () => {
    const [finding] = only(
      checkSql(withLockTimeout('ALTER TABLE "sales.eu"."Order" ADD CONSTRAINT uq UNIQUE (id);')),
      'migration-constraint-without-index',
    );
    assert.match(finding.example.after, /ON "sales.eu"\."Order"/);
    assert.match(finding.example.after, /ALTER TABLE "sales.eu"\."Order"/);
  });

  test('multi-index and CASCADE drops retain the diagnostic without a concurrent rewrite', () => {
    const specimens = [
      'DROP INDEX IF EXISTS "sales.eu"."first.idx", sales."second idx";',
      'DROP INDEX IF EXISTS sales."first.idx" CASCADE;',
    ];
    for (const sql of specimens) {
      const [finding] = only(checkSql(sql), 'migration-index-not-concurrent');
      assert.equal(finding.example.before, sql.slice(0, -1));
      assert.doesNotMatch(finding.example.after, /DROP INDEX CONCURRENTLY IF EXISTS/);
      assert.match(finding.suggestion, /maintenance window/);
    }
    const [single] = only(
      checkSql('BEGIN; DROP INDEX IF EXISTS "sales.eu"."first.idx"; COMMIT;'),
      'migration-index-not-concurrent',
    );
    assert.equal(single.example.after, 'DROP INDEX CONCURRENTLY IF EXISTS "sales.eu"."first.idx"');
    assert.match(single.suggestion, /outside any `BEGIN/);
  });

  test('lock_timeout uses the effective value and transaction scope before each DDL', () => {
    const alter = 'ALTER TABLE orders ADD COLUMN note text;';
    for (const [configuration, line] of [
      ["SET lock_timeout = '5s';\nRESET lock_timeout;", 3],
      ["SET lock_timeout = '5s';\nSET lock_timeout TO DEFAULT;", 3],
      ["SET lock_timeout = '5s';\nSELECT pg_catalog.set_config('lock_timeout', '0 min', false);", 3],
      ["SELECT set_config('lock_timeout', '0', false);", 2],
      ["SET lock_timeout = '500us';", 2],
      ["SET LOCAL lock_timeout = '5s';", 2],
      ["BEGIN;\nSET LOCAL lock_timeout = '5s';\nCOMMIT;", 4],
      ["BEGIN;\nSET lock_timeout = '5s';\nROLLBACK;", 4],
      ["BEGIN;\nSET LOCAL lock_timeout = '5s';\nCOMMIT AND CHAIN;", 4],
      ["BEGIN;\nSAVEPOINT saved;\nSET LOCAL lock_timeout = '5s';\nROLLBACK TO saved;", 5],
      ["SELECT 'set_config(''lock_timeout'', ''5s'', false)';", 2],
    ] as const) {
      assert.deepEqual(
        only(checkSql(`${configuration}\n${alter}`), 'migration-missing-lock-timeout').map(({ line }) => line),
        [line],
        configuration,
      );
    }
    for (const configuration of [
      "SET lock_timeout = '5s';",
      "BEGIN;\nSET lock_timeout = '5s';\nSELECT set_config('lock_timeout', '2s', 1 = 1);",
      "BEGIN;\nSET lock_timeout = '5s';\nSELECT set_config('lock_timeout', '2s', 1 = 1);\nCOMMIT;",
      "SET lock_timeout = '900us';",
      "SELECT pg_catalog.set_config('lock_timeout', '5s', false);",
      "BEGIN;\nSET LOCAL lock_timeout = '5s';",
      "BEGIN;\nSET lock_timeout = '5s';\nCOMMIT;",
      "SET lock_timeout = '5s';\nBEGIN;\nSET LOCAL lock_timeout = 0;\nCOMMIT;",
      "BEGIN;\nSET LOCAL lock_timeout = '5s';\nSAVEPOINT saved;\nSET LOCAL lock_timeout = 0;\nROLLBACK TO saved;",
    ]) {
      assert.deepEqual(
        only(checkSql(`${configuration}\n${alter}`), 'migration-missing-lock-timeout'),
        [],
        configuration,
      );
    }
  });

  test('a nested Knex savepoint on the callback parameter keeps the outer timeout', () => {
    const migration = [
      'export const config = { transaction: false };',
      'export async function up(knex) {',
      '  await knex.transaction(async (knex) => {',
      `    await knex.raw("SET LOCAL lock_timeout = '5s'");`,
      '    await knex.transaction(async (knex) => {',
      `      await knex.raw('ALTER TABLE orders ADD COLUMN note text');`,
      '    });',
      '  });',
      '}',
    ].join('\n');
    assert.deepEqual(only(checkCode(migration, '20260101_setup.ts'), 'migration-missing-lock-timeout'), []);
  });

  test('local timeout scope ends at its Knex transaction callback', () => {
    const migration = (outer: string, local: string) =>
      [
        'export const config = { transaction: false };',
        'export async function up(knex) {',
        outer,
        `  await knex.transaction(async (trx) => { await trx.raw("SET LOCAL lock_timeout = '${local}'"); });`,
        "  await knex.transaction(async (trx) => { await trx.raw('ALTER TABLE orders ADD COLUMN note text'); });",
        '}',
      ].join('\n');
    const timeoutRule = 'migration-missing-lock-timeout';
    assert.deepEqual(
      only(checkCode(migration('', '5s'), '20260101_setup.ts'), timeoutRule).map(({ line }) => line),
      [5],
    );
    const ownSetting = migration('', '0').replace(
      "await trx.raw('ALTER TABLE",
      `await trx.raw("SET LOCAL lock_timeout = '2s'"); await trx.raw('ALTER TABLE`,
    );
    assert.deepEqual(only(checkCode(ownSetting, '20260101_setup.ts'), timeoutRule), []);
  });

  test('k12-style create-table-then-index is silent', () => {
    const findings = checkCode(fixture('typeorm-create-table-then-index.ts'));
    assert.deepEqual(findings, []);
  });

  test('VACUUM FULL, CLUSTER and plain REINDEX rewrite or block; REINDEX CONCURRENTLY outside a transaction is fine', () => {
    const findings = only(
      checkSql(
        'VACUUM FULL orders;\nCLUSTER orders USING i;\nREINDEX TABLE orders;\nREINDEX TABLE CONCURRENTLY orders;\nVACUUM orders;',
      ),
      'migration-table-rewrite-command',
    );
    assert.deepEqual(
      findings.map((finding: MigrationFinding) => finding.line),
      [1, 2, 3],
    );
    assert.match(findings[0].message, /pg_repack/);
    assert.equal(findings[2].example.after, 'REINDEX TABLE CONCURRENTLY orders');
  });
});

describe('Postgres column rules', () => {
  before(() => prepareDialect('postgres'));

  test('NOT NULL column without a default on an existing table', () => {
    const findings = checkSql(withLockTimeout('ALTER TABLE "Order" ADD COLUMN "state" text NOT NULL;'));
    assert.deepEqual(rules(findings), ['migration-not-null-without-default']);
    assertFindingShape(findings[0]);
    assert.match(findings[0].message, /^`ADD COLUMN state \.\.\. NOT NULL` has no default, so it fails on `"Order"`/);
    assert.match(findings[0].message, /Add it nullable \(or with a constant `DEFAULT`/);
  });

  test('NOT NULL with a constant default, identity, nullable columns and new tables are silent', () => {
    const sql = withLockTimeout(
      "ALTER TABLE orders ADD COLUMN state text NOT NULL DEFAULT 'new';\n" +
        'ALTER TABLE orders ADD COLUMN note text;\n' +
        'ALTER TABLE orders ADD COLUMN created timestamptz NOT NULL DEFAULT now();\n' +
        'ALTER TABLE orders ADD COLUMN stamp timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP;\n' +
        "ALTER TABLE orders ADD COLUMN tags text[] NOT NULL DEFAULT '{}'::text[];\n" +
        'CREATE TABLE fresh (id int);\nALTER TABLE fresh ADD COLUMN state text NOT NULL;',
    );
    assert.deepEqual(rules(checkSql(sql)), []);
  });

  test('a table emptied by TRUNCATE earlier in the transaction has no rows to rewrite (k12-style)', () => {
    const typeorm = `export class RemoveCoursesUnitsDirect1700000000062 {
  async up(queryRunner) {
    await queryRunner.query(\`TRUNCATE TABLE "lesson_progress", "course_units" CASCADE\`);
    await queryRunner.query(\`ALTER TABLE "course_units" ADD COLUMN "subject_id" uuid NOT NULL\`);
    await queryRunner.query(\`CREATE INDEX "unit_subject_idx" ON "course_units" ("subject_id")\`);
    await queryRunner.query(\`ALTER TABLE "lessons" ADD COLUMN "course_id" uuid NOT NULL\`);
  }
}`;
    const findings = checkCode(typeorm);
    assert.deepEqual(
      findings.map((finding) => [finding.ruleId, finding.line]),
      [
        ['migration-missing-lock-timeout', 3],
        ['migration-not-null-without-default', 6],
      ],
    );
    assert.match(findings[0].message, /^`TRUNCATE TABLE "lesson_progress", "course_units" CASCADE` waits for a lock/);
    // Outside a transaction rows can arrive between statements, so the table is not treated as
    // empty.
    const autocommit = checkSql('TRUNCATE orders;\nALTER TABLE orders ADD COLUMN state text NOT NULL;');
    assert.ok(rules(autocommit).includes('migration-not-null-without-default'));
    assert.ok(
      rules(checkSql('BEGIN;\nTRUNCATE orders;\nALTER TABLE orders DROP COLUMN legacy;\nCOMMIT;')).includes(
        'migration-breaking-drop',
      ),
    );
  });

  test('rolling back to a savepoint restores the rows of tables emptied after it', () => {
    const rewrites = (sql: string) =>
      only(checkSql(withLockTimeout('BEGIN;\n' + sql)), 'migration-column-type-rewrite').map(({ line, column }) => [
        line,
        column,
      ]);
    const renameAndRewrite =
      '\nALTER TABLE orders RENAME TO purchases;\nALTER TABLE purchases ALTER COLUMN code TYPE bigint;\nCOMMIT;';
    assert.deepEqual(rewrites('SAVEPOINT s;\nTRUNCATE orders;\nROLLBACK TO s;' + renameAndRewrite), [[7, 36]]);
    assert.deepEqual(
      rewrites('SAVEPOINT s;\nTRUNCATE orders;\nSAVEPOINT s;\nRELEASE s;\nROLLBACK TO s;' + renameAndRewrite),
      [[9, 36]],
    );
    assert.deepEqual(rewrites('TRUNCATE orders;\nSAVEPOINT s;\nROLLBACK TO s;' + renameAndRewrite), []);
    assert.deepEqual(rewrites('SAVEPOINT s;\nTRUNCATE orders;\nRELEASE s;' + renameAndRewrite), []);
  });

  test('a dropped index warns again once the TRUNCATE of its table is rolled back', () => {
    const dropIndexFindings = (sql: string) => {
      const registry = createPostgresRegistry();
      checkSql('CREATE INDEX orders_code ON orders (code);', 'sql', registry);
      const findings = checkSql(withLockTimeout('BEGIN;\n' + sql + '\nDROP INDEX orders_code;'), 'sql', registry);
      return only(findings, 'migration-index-not-concurrent').map(({ line, column }) => [line, column]);
    };
    assert.deepEqual(dropIndexFindings('SAVEPOINT s;\nTRUNCATE orders;\nROLLBACK TO s;'), [[6, 1]]);
    assert.deepEqual(dropIndexFindings('TRUNCATE orders;\nSAVEPOINT s;\nROLLBACK TO s;'), []);
    // The rolled-back rename leaves the index recorded under `purchases`, which now names another table.
    assert.deepEqual(
      dropIndexFindings(
        'SAVEPOINT s;\nALTER TABLE orders RENAME TO purchases;\nROLLBACK TO s;\n' +
          'TRUNCATE other;\nALTER TABLE other RENAME TO purchases;',
      ),
      [[8, 1]],
    );
    // A rolled-back rename of an unrelated table leaves the emptied-table exemption intact.
    assert.deepEqual(
      dropIndexFindings('SAVEPOINT s;\nALTER TABLE other RENAME TO another;\nROLLBACK TO s;\nTRUNCATE orders;'),
      [],
    );
    // A rename made before the rolled-back savepoint is not undone by the rollback.
    assert.deepEqual(
      dropIndexFindings('ALTER TABLE orders RENAME TO archived;\nSAVEPOINT s;\nROLLBACK TO s;\nTRUNCATE archived;'),
      [],
    );
    // An unqualified index name may resolve elsewhere after a search-path change.
    assert.deepEqual(dropIndexFindings('TRUNCATE orders;\nSET search_path = other;'), [[5, 1]]);
  });

  test('a change through a qualified or unqualified name makes the records of the other uncertain', () => {
    const lastFindings = (...migrations: string[]) => {
      const registry = createPostgresRegistry();
      return migrations.map((sql) => rules(checkSql(withLockTimeout(sql), 'sql', registry))).at(-1);
    };
    for (const [recorded, changed] of [
      ['public.orders', 'orders'],
      ['orders', 'public.orders'],
    ]) {
      assert.deepEqual(
        lastFindings(
          `CREATE TABLE ${recorded} (code varchar(10));`,
          `ALTER TABLE ${changed} ALTER COLUMN code TYPE varchar(100);`,
          `ALTER TABLE ${recorded} ALTER COLUMN code TYPE varchar(50);`,
        ),
        ['migration-column-type-rewrite'],
      );
      assert.deepEqual(
        lastFindings(
          `ALTER TABLE ${recorded} ADD CONSTRAINT nn CHECK (code IS NOT NULL);`,
          `ALTER TABLE ${changed} DROP CONSTRAINT nn;`,
          `ALTER TABLE ${recorded} ALTER COLUMN code SET NOT NULL;`,
        ),
        ['migration-set-not-null-scan'],
      );
    }
    assert.deepEqual(
      lastFindings(
        'CREATE TABLE sales.orders (code varchar(10));',
        'ALTER TABLE archive.orders ALTER COLUMN code TYPE varchar(100);',
        'ALTER TABLE sales.orders ALTER COLUMN code TYPE varchar(50);',
      ),
      [],
    );
  });

  test('builder columns use framework wording; Sequelize client-side UUIDV4 is not a database default', () => {
    const findings = checkCode(
      "module.exports = { async up(queryInterface, Sequelize) { await queryInterface.sequelize.query(\"SET lock_timeout = '5s'\"); await queryInterface.addColumn('Reports', 'uid', { type: Sequelize.UUID, allowNull: false, defaultValue: Sequelize.UUIDV4 }); } };",
      'm.cjs',
    );
    assert.deepEqual(rules(findings), ['migration-not-null-without-default']);
    assert.match(findings[0].message, /Add it with `allowNull: true`/);
  });

  test('volatile defaults, serial and identity columns rewrite the table', () => {
    const findings = checkSql(
      withLockTimeout(
        'ALTER TABLE "Order" ADD COLUMN "publicId" uuid NOT NULL DEFAULT gen_random_uuid();\n' +
          'ALTER TABLE orders ADD COLUMN seq bigserial;\n' +
          'ALTER TABLE orders ADD COLUMN n int GENERATED ALWAYS AS IDENTITY;\n' +
          'ALTER TABLE orders ADD COLUMN r float8 DEFAULT random() * 10;\n' +
          'ALTER TABLE orders ADD COLUMN c text DEFAULT custom_fn();',
      ),
    );
    assert.deepEqual(
      findings.map((finding) => [finding.ruleId, finding.line]),
      [
        ['migration-volatile-default', 2],
        ['migration-volatile-default', 3],
        ['migration-volatile-default', 4],
        ['migration-volatile-default', 5],
        ['migration-volatile-default', 6],
      ],
    );
    assertFindingShape(findings[0]);
    const identity = findings[2];
    assert.match(identity.suggestion, /NOT NULL.*identity.*sequence/);
    assert.doesNotMatch([identity.message, identity.suggestion, identity.example.after].join(' '), /SET DEFAULT/);
    assert.equal(
      findings[0].message,
      '`DEFAULT gen_random_uuid()` is volatile, so `ADD COLUMN "publicId"` rewrites the whole `"Order"` table under an ' +
        'ACCESS EXCLUSIVE lock, blocking reads and writes until it finishes. Add the column without a default, then ' +
        '`ALTER TABLE "Order" ALTER COLUMN "publicId" SET DEFAULT gen_random_uuid();` so only new rows get it, and ' +
        'backfill existing rows in batches. A constant or `now()` default would be instant.',
    );
  });

  test('a default built from a template hole is not judged', () => {
    const findings = checkCode(
      'export class M implements MigrationInterface { async up(queryRunner: QueryRunner) { await queryRunner.query("SET lock_timeout = \'5s\'"); await queryRunner.query(`ALTER TABLE t ADD COLUMN a text DEFAULT ${value}`); } }',
    );
    assert.deepEqual(rules(findings), []);
  });

  test('column type changes rewrite unless they are known safe widenings', () => {
    const registry = createPostgresRegistry();
    checkSql(
      'CREATE TABLE orders (code varchar(20), total numeric(10,2), qty int, name text, label varchar(50));',
      'sql',
      registry,
    );
    const findings = checkSql(
      withLockTimeout(
        'ALTER TABLE orders ALTER COLUMN code TYPE varchar(40);\n' +
          'ALTER TABLE orders ALTER COLUMN total TYPE numeric(12,2);\n' +
          'ALTER TABLE orders ALTER COLUMN name TYPE varchar;\n' +
          'ALTER TABLE orders ALTER COLUMN qty TYPE bigint;\n' +
          'ALTER TABLE orders ALTER COLUMN label TYPE varchar(10);\n' +
          'ALTER TABLE orders ALTER COLUMN code TYPE text;',
      ),
      'sql',
      registry,
    );
    assert.deepEqual(
      findings.map((finding) => [finding.ruleId, finding.line]),
      [
        ['migration-column-type-rewrite', 5],
        ['migration-column-type-rewrite', 6],
      ],
    );
    assertFindingShape(findings[0]);
    assert.match(findings[0].message, /^`ALTER COLUMN qty TYPE bigint` from `integer` to `bigint` rewrites `orders`/);
  });

  test('a type change with an unknown previous type is reported with the widening caveat', () => {
    const [finding] = checkSql(withLockTimeout('ALTER TABLE orders ALTER COLUMN code TYPE varchar(64);'));
    assert.equal(finding.ruleId, 'migration-column-type-rewrite');
    assert.match(finding.message, /If `code` is currently a shorter `varchar`/);
    assert.deepEqual(rules(checkSql('CREATE TABLE t (a int);\nALTER TABLE t ALTER COLUMN a TYPE bigint;')), []);
  });

  test('a validated check follows a renamed column and cannot protect a later column with its old name', () => {
    const registry = createPostgresRegistry();
    const run = (sql: string) => checkSql(withLockTimeout(sql), 'sql', registry);
    run('ALTER TABLE orders ADD CONSTRAINT nn CHECK (state IS NOT NULL);');
    run('ALTER TABLE orders RENAME COLUMN state TO status;');
    run('ALTER TABLE orders ADD COLUMN state text;');
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN status SET NOT NULL;')), []);
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;')), [
      'migration-set-not-null-scan',
    ]);
    run('ALTER TABLE orders DROP COLUMN status;');
    run('ALTER TABLE orders ADD COLUMN status text;');
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN status SET NOT NULL;')), [
      'migration-set-not-null-scan',
    ]);
  });

  test('validation follows a renamed constraint and dropping the last proof restores the scan warning', () => {
    const registry = createPostgresRegistry();
    const run = (sql: string) => checkSql(withLockTimeout(sql), 'sql', registry);
    run('ALTER TABLE orders ADD CONSTRAINT nn CHECK (state IS NOT NULL) NOT VALID;');
    run('ALTER TABLE orders RENAME CONSTRAINT nn TO renamed_nn;');
    run('ALTER TABLE orders VALIDATE CONSTRAINT renamed_nn;');
    run('ALTER TABLE orders ADD CONSTRAINT another_nn CHECK (state IS NOT NULL);');
    run('ALTER TABLE orders DROP CONSTRAINT another_nn;');
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;')), []);
    run('ALTER TABLE orders ALTER COLUMN state DROP NOT NULL;');
    run('ALTER TABLE orders DROP CONSTRAINT renamed_nn;');
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;')), [
      'migration-set-not-null-scan',
    ]);
  });

  test('an unnamed proof is no longer certain after dropping an untracked constraint name', () => {
    const registry = createPostgresRegistry();
    const run = (sql: string) => checkSql(withLockTimeout(sql), 'sql', registry);
    run('ALTER TABLE orders ADD CHECK (state IS NOT NULL);');
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;')), []);
    run('ALTER TABLE orders ALTER COLUMN state DROP NOT NULL;');
    run('ALTER TABLE orders DROP CONSTRAINT orders_state_check;');
    assert.deepEqual(rules(run('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;')), [
      'migration-set-not-null-scan',
    ]);
  });

  test('SET NOT NULL scans unless a validated CHECK (col IS NOT NULL) exists', () => {
    const findings = checkSql(withLockTimeout('ALTER TABLE "Order" ALTER COLUMN "state" SET NOT NULL;'));
    assert.deepEqual(rules(findings), ['migration-set-not-null-scan']);
    assertFindingShape(findings[0]);
    assert.match(findings[0].message, /CHECK \(state IS NOT NULL\) NOT VALID;`, then in a later migration/);

    const registry = createPostgresRegistry();
    checkSql('ALTER TABLE orders ADD CONSTRAINT orders_state_nn CHECK (state IS NOT NULL) NOT VALID;', 'sql', registry);
    assert.deepEqual(
      rules(checkSql(withLockTimeout('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;'), 'sql', registry)),
      ['migration-set-not-null-scan'],
    );
    checkSql('ALTER TABLE orders VALIDATE CONSTRAINT orders_state_nn;', 'sql', registry);
    assert.deepEqual(
      rules(checkSql(withLockTimeout('ALTER TABLE orders ALTER COLUMN state SET NOT NULL;'), 'sql', registry)),
      [],
    );
  });
});

describe('Postgres constraint rules', () => {
  before(() => prepareDialect('postgres'));

  test('FOREIGN KEY and CHECK without NOT VALID on an existing table', () => {
    const findings = checkSql(
      withLockTimeout(
        'ALTER TABLE "Order" ADD CONSTRAINT "Order_storeId_fkey" FOREIGN KEY ("storeId") REFERENCES "Store"("id");\n' +
          'ALTER TABLE orders ADD CONSTRAINT positive CHECK (total > 0);',
      ),
    );
    assert.deepEqual(rules(findings), ['migration-constraint-not-valid', 'migration-constraint-not-valid']);
    assertFindingShape(findings[0]);
    assert.equal(
      findings[0].message,
      '`ADD CONSTRAINT "Order_storeId_fkey" FOREIGN KEY` on existing table `"Order"` checks every row while holding ' +
        'a SHARE ROW EXCLUSIVE lock on it and on the referenced table, blocking writes to both. Add `NOT VALID`, then ' +
        'run `ALTER TABLE "Order" VALIDATE CONSTRAINT "Order_storeId_fkey";` in a later migration; validation takes a ' +
        'lock that allows reads and writes. New and updated rows are checked as soon as the `NOT VALID` constraint exists.',
    );
    assert.match(findings[1].message, /ACCESS EXCLUSIVE lock/);
  });

  test('NOT VALID, constraints on new tables and VALIDATE outside a transaction are silent', () => {
    const sql = withLockTimeout(
      'ALTER TABLE orders ADD CONSTRAINT fk FOREIGN KEY (a) REFERENCES u(id) NOT VALID;\n' +
        'ALTER TABLE orders VALIDATE CONSTRAINT fk;\n' +
        'CREATE TABLE fresh (a int);\nALTER TABLE fresh ADD CONSTRAINT fk2 FOREIGN KEY (a) REFERENCES u(id);\n' +
        'ALTER TABLE fresh ADD CONSTRAINT u UNIQUE (a);',
    );
    assert.deepEqual(rules(checkSql(sql)), []);
  });

  test('VALIDATE in the same transaction as its NOT VALID add', () => {
    const sql = withLockTimeout(
      'ALTER TABLE orders ADD CONSTRAINT fk FOREIGN KEY (a) REFERENCES u(id) NOT VALID;\n' +
        'ALTER TABLE orders VALIDATE CONSTRAINT fk;',
    );
    const findings = checkSql(sql, 'prisma');
    assert.deepEqual(rules(findings), ['migration-constraint-not-valid']);
    assert.deepEqual(locations(findings), [[3, 40]]);
    assert.match(findings[0].message, /same transaction as its `NOT VALID` add/);
  });

  test('VALIDATE distinguishes separate transaction intervals and the framework transaction default', () => {
    const add = 'ALTER TABLE staging.orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;';
    const validate = 'ALTER TABLE staging.orders VALIDATE CONSTRAINT positive;';
    const findings = (sql: string, framework?: string) =>
      only(checkSql(withLockTimeout(sql), framework), 'migration-constraint-not-valid');
    for (const boundary of ['COMMIT; BEGIN;', 'ROLLBACK; BEGIN;', 'COMMIT AND CHAIN;']) {
      assert.deepEqual(findings(`BEGIN; ${add} ${boundary} ${validate} COMMIT;`), [], boundary);
    }
    assert.deepEqual(findings(`${add} ${validate}`), []);
    assert.deepEqual(locations(findings([add, validate].join('\n'), 'drizzle')), [[3, 48]]);
  });

  test('VALIDATE distinguishes tables sharing the same constraint name', () => {
    const add = 'ALTER TABLE staging.orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;';
    const findings = (table: string) =>
      only(
        checkSql(
          withLockTimeout(['BEGIN;', add, `ALTER TABLE ${table} VALIDATE CONSTRAINT positive;`, 'COMMIT;'].join('\n')),
        ),
        'migration-constraint-not-valid',
      );
    assert.deepEqual(findings('public.orders'), []);
    assert.deepEqual(findings('staging.invoices'), []);
    assert.deepEqual(locations(findings('orders')), [[4, 40]]);
    assert.match(findings('orders')[0].contextualReason ?? '', /search path/);
    assert.deepEqual(locations(findings('staging.orders')), [[4, 48]]);
  });

  test('VALIDATE only traces an add that survives rollback to a savepoint', () => {
    const add = 'ALTER TABLE orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;';
    const validate = 'ALTER TABLE orders VALIDATE CONSTRAINT positive;';
    const findingsAfter = (steps: string[]) =>
      only(
        checkSql(withLockTimeout(['BEGIN;', ...steps, validate, 'COMMIT;'].join('\n'))),
        'migration-constraint-not-valid',
      );
    assert.deepEqual(findingsAfter(['SAVEPOINT before_add;', add, 'ROLLBACK TO before_add;']), []);
    assert.deepEqual(locations(findingsAfter([add, 'SAVEPOINT after_add;', 'ROLLBACK TO after_add;'])), [[6, 40]]);
    assert.deepEqual(locations(findingsAfter(['SAVEPOINT before_add;', add, 'RELEASE before_add;'])), [[6, 40]]);
  });

  test('VALIDATE traces constraint adds through rolled-back search_path changes only', () => {
    const findings = (afterSetting: string) =>
      only(
        checkSql(
          withLockTimeout(
            [
              'BEGIN;',
              'ALTER TABLE orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;',
              'SAVEPOINT before_setting;',
              'SET LOCAL search_path = staging;',
              afterSetting,
              'ALTER TABLE orders VALIDATE CONSTRAINT positive;',
              'COMMIT;',
            ].join('\n'),
          ),
        ),
        'migration-constraint-not-valid',
      );
    assert.deepEqual(locations(findings('ROLLBACK TO before_setting;')), [[7, 40]]);
    assert.deepEqual(findings('RELEASE before_setting;'), []);
  });

  test('VALIDATE follows table renames that survive within the current transaction', () => {
    const add = 'ALTER TABLE staging.orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;';
    const rename = 'ALTER TABLE staging.orders RENAME TO archived_orders;';
    const findings = (steps: string[], table: string) =>
      only(
        checkSql(
          withLockTimeout(
            ['BEGIN;', add, ...steps, `ALTER TABLE ${table} VALIDATE CONSTRAINT positive;`, 'COMMIT;'].join('\n'),
          ),
        ),
        'migration-constraint-not-valid',
      );
    assert.deepEqual(locations(findings([rename], 'staging.archived_orders')), [[5, 57]]);
    assert.deepEqual(
      locations(
        findings(
          [rename, 'ALTER TABLE staging.archived_orders RENAME TO completed_orders;'],
          'staging.completed_orders',
        ),
      ),
      [[6, 58]],
    );
    assert.deepEqual(findings([rename], 'public.archived_orders'), []);
    assert.deepEqual(
      findings(
        [rename, 'CREATE TABLE staging.orders (total int CONSTRAINT positive CHECK (total > 0));'],
        'staging.orders',
      ),
      [],
    );
    const rollback = ['SAVEPOINT before_rename;', rename, 'ROLLBACK TO before_rename;'];
    assert.deepEqual(locations(findings(rollback, 'staging.orders')), [[7, 48]]);
    assert.deepEqual(findings(rollback, 'staging.archived_orders'), []);
  });

  test('VALIDATE distinguishes separate Knex transaction callbacks', () => {
    const add = 'ALTER TABLE orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;';
    const validate = 'ALTER TABLE orders VALIDATE CONSTRAINT positive;';
    const findings = (body: string) =>
      only(
        checkCode(
          `exports.config = { transaction: false }; exports.up = async (knex) => { ${body} };`,
          '20260101_setup.js',
        ),
        'migration-constraint-not-valid',
      );
    assert.deepEqual(
      findings(
        `await knex.transaction(async (trx) => { await trx.raw('${add}'); });
         await knex.transaction(async (trx) => { await trx.raw('${validate}'); });`,
      ),
      [],
    );
    const body = [
      'await knex.transaction(async (trx) => {',
      `  await trx.raw('${add}');`,
      `  await trx.raw('${validate}');`,
      '});',
    ].join('\n');
    assert.deepEqual(locations(findings(body)), [[3, 57]]);
    const nested = [
      'await knex.transaction(async (trx) => {',
      `  await trx.raw('${add}');`,
      "  await trx.transaction(async (innerTrx) => { await innerTrx.raw('CREATE TABLE unrelated (id int);'); });",
      `  await trx.raw('${validate}');`,
      '});',
    ].join('\n');
    assert.deepEqual(locations(findings(nested)), [[4, 57]]);
    assert.deepEqual(locations(findings(nested.replace('await trx.transaction(', 'await knex.transaction('))), [
      [4, 57],
    ]);
  });

  test('VALIDATE reports possible mixed qualification as contextual', () => {
    const warnings = (table: string) =>
      only(
        checkSql(
          [
            'BEGIN;',
            'ALTER TABLE app.orders ADD CONSTRAINT positive CHECK (total > 0) NOT VALID;',
            `ALTER TABLE ${table} VALIDATE CONSTRAINT positive;`,
            'COMMIT;',
          ].join('\n'),
        ),
        'migration-constraint-not-valid',
      );
    assert.deepEqual(warnings('public.orders'), []);
    const contextual = warnings('orders');
    assert.deepEqual(locations(contextual), [[3, 40]]);
    assert.match(contextual[0].contextualReason ?? '', /search path/);
  });

  test('UNIQUE and PRIMARY KEY without USING INDEX', () => {
    const findings = checkSql(
      withLockTimeout(
        'ALTER TABLE orders ADD CONSTRAINT orders_code_key UNIQUE (code);\n' +
          'ALTER TABLE orders ADD PRIMARY KEY (id);\n' +
          'ALTER TABLE orders ADD CONSTRAINT orders_ref_key UNIQUE USING INDEX orders_ref_idx;',
      ),
    );
    assert.deepEqual(
      findings.map((finding) => [finding.ruleId, finding.line]),
      [
        ['migration-constraint-without-index', 2],
        ['migration-constraint-without-index', 3],
      ],
    );
    assertFindingShape(findings[0]);
    assert.match(
      findings[0].message,
      /Build the index first with `CREATE UNIQUE INDEX CONCURRENTLY orders_code_key ON orders \(\.\.\.\);`/,
    );
    assert.match(findings[1].message, /primary key also needs NOT NULL columns/);
  });

  test('an inline primary key builds a blocking index on an existing table', () => {
    const findings = only(
      checkSql('ALTER TABLE orders ADD COLUMN reference text PRIMARY KEY;'),
      'migration-constraint-without-index',
    );
    assert.equal(findings.length, 1);
    assert.match(findings[0].message, /PRIMARY KEY/);
  });

  test('an inline UNIQUE on an added column builds a blocking index on an existing table', () => {
    const existing = only(
      checkSql(
        withLockTimeout(
          'ALTER TABLE orders ADD COLUMN reference text CONSTRAINT orders_reference_key UNIQUE;\n' +
            'ALTER TABLE orders ADD COLUMN note text;',
        ),
      ),
      'migration-constraint-without-index',
    );
    assert.deepEqual(
      existing.map(({ line }) => line),
      [2],
    );
    assert.match(existing[0].message, /ADD COLUMN.+UNIQUE.+blocks reads and writes/);
    assert.match(existing[0].suggestion, /Add the column without.*CREATE UNIQUE INDEX CONCURRENTLY.*USING INDEX/);
    assert.deepEqual(
      only(
        checkSql('CREATE TABLE fresh (id integer);\nALTER TABLE fresh ADD COLUMN reference text UNIQUE;'),
        'migration-constraint-without-index',
      ),
      [],
    );
  });

  test('Knex builder index drops and explicit transactions keep their own guidance', () => {
    const drop = checkCode(
      "exports.up = async (knex) => { await knex.schema.alterTable('orders', (t) => { t.dropIndex(['code']); }); };",
      'm.js',
    );
    assert.ok(rules(drop).includes('migration-index-not-concurrent'));
    const transaction = checkCode(
      "exports.up = async (knex) => { await knex.transaction(async (trx) => { await trx.raw('CREATE INDEX CONCURRENTLY idx ON orders (code)'); }); };",
      'm.js',
    );
    const [finding] = only(transaction, 'migration-concurrent-in-transaction');
    assert.doesNotMatch(finding.suggestion, /sequelize/);
  });

  test('Knex unique() and TypeORM createForeignKey are builder constraints', () => {
    const knex = checkCode(
      "exports.up = async (knex) => { await knex.raw(\"SET lock_timeout = '5s'\"); await knex.schema.alterTable('orders', (t) => { t.unique(['code']); }); };",
      'm.js',
    );
    assert.deepEqual(rules(knex), ['migration-constraint-without-index']);
    const typeorm = checkCode(
      "export class F implements MigrationInterface { async up(queryRunner: QueryRunner) { await queryRunner.query(\"SET lock_timeout = '5s'\"); await queryRunner.createForeignKey('orders', new TableForeignKey({})); } }",
    );
    assert.deepEqual(rules(typeorm), ['migration-constraint-not-valid']);
    assert.match(typeorm[0].message, /Add it with a raw query ending in `NOT VALID`/);
  });

  test('inline foreign key and check constraints on ADD COLUMN distinguish cheap nullable FKs from validated constraints', () => {
    const cheapNullableFk = checkSql(
      withLockTimeout('ALTER TABLE orders ADD COLUMN customer_id integer REFERENCES customers(id);'),
    );
    assert.deepEqual(rules(cheapNullableFk), []);

    const validatedDefaultFk = checkSql(
      withLockTimeout('ALTER TABLE orders ADD COLUMN customer_id integer DEFAULT 1 REFERENCES customers(id);'),
    );
    assert.deepEqual(
      validatedDefaultFk.map((finding) => [finding.ruleId, finding.line]),
      [['migration-constraint-not-valid', 2]],
    );
    assert.match(validatedDefaultFk[0].message, /ACCESS EXCLUSIVE lock on it/);
    assert.doesNotMatch(validatedDefaultFk[0].example?.after ?? '', /ADD COLUMN/);

    const inlineCheck = checkSql(withLockTimeout('ALTER TABLE orders ADD COLUMN value integer CHECK (value > 0);'));
    assert.deepEqual(
      inlineCheck.map((finding) => [finding.ruleId, finding.line]),
      [['migration-constraint-not-valid', 2]],
    );

    const notEnforcedCheck = checkSql(
      withLockTimeout('ALTER TABLE orders ADD COLUMN value integer CHECK (value > 0) NOT ENFORCED;'),
    );
    assert.deepEqual(rules(notEnforcedCheck), []);
  });
});

describe('Postgres compatibility rules', () => {
  before(() => prepareDialect('postgres'));

  test('DROP COLUMN and DROP TABLE on existing tables', () => {
    const findings = checkSql(
      withLockTimeout('ALTER TABLE "Order" DROP COLUMN "legacy";\nDROP TABLE IF EXISTS old_audit;'),
    );
    assert.deepEqual(rules(findings), ['migration-breaking-drop', 'migration-breaking-drop']);
    assertFindingShape(findings[0]);
    assert.equal(
      findings[0].message,
      '`DROP COLUMN legacy` breaks app versions still running during the deploy, because they still read or write ' +
        '`"Order".legacy`. Remove all reads and writes (and the ORM field), deploy, then drop it in a later release. ' +
        'If no deployed version uses it any more, mark it reviewed.',
    );
    assert.deepEqual(rules(checkSql('CREATE TABLE tmp (a int);\nDROP TABLE tmp;')), []);
  });

  test('a dropped column named by a template hole is still reported, by table', () => {
    const findings = checkCode(
      'export class D implements MigrationInterface { async up(queryRunner: QueryRunner) { await queryRunner.query("SET lock_timeout = \'5s\'"); for (const column of columns) { await queryRunner.query(`ALTER TABLE "admissions" DROP COLUMN "${column}"`); } } }',
    );
    assert.deepEqual(rules(findings), ['migration-breaking-drop']);
    assert.match(findings[0].message, /`DROP COLUMN \$\{\.\.\.\}`/);
  });

  test('column and table renames; index renames are fine', () => {
    const findings = checkSql(
      withLockTimeout(
        'ALTER TABLE orders RENAME COLUMN total TO amount;\nALTER TABLE orders RENAME TO purchases;\nALTER INDEX i RENAME TO j;',
      ),
    );
    assert.deepEqual(rules(findings), ['migration-breaking-rename', 'migration-breaking-rename']);
    assertFindingShape(findings[0]);
    assert.match(findings[0].message, /^`RENAME COLUMN total TO amount` breaks app versions still running/);
    assert.match(findings[0].message, /Add amount, dual-write both columns, switch reads to amount, then drop total/);
  });

  test('parser rejections are findings, contextual when the SQL has template holes', () => {
    const [finding] = checkSql('CREATE INDX i ON t (a);');
    assert.equal(finding.ruleId, 'migration-unparsed');
    assert.match(finding.message, /syntax error at or near "INDX"` at line 1/);
    assert.equal(finding.contextualReason, undefined);

    const dynamic = checkCode(
      'export class X implements MigrationInterface { async up(queryRunner: QueryRunner) { await queryRunner.query(`CREATE INDEX i ON t (${columns.join(", ")}) WHERE`); } }',
    );
    assert.equal(dynamic[0].ruleId, 'migration-unparsed');
    assert.match(reasonOf(dynamic[0]), /interpolated/);
  });

  test('renaming a table away and recreating its name in the same transaction is not breaking', () => {
    const findings = checkSql(
      withLockTimeout(
        'BEGIN;\nALTER TABLE events RENAME TO events_old;\nCREATE TABLE events (id int) PARTITION BY RANGE (id);\nINSERT INTO events SELECT * FROM events_old;\nDROP TABLE events_old;\nCOMMIT;',
      ),
    );
    assert.deepEqual(only(findings, 'migration-breaking-rename'), []);
    assert.deepEqual(only(findings, 'migration-breaking-drop'), []);
  });

  test('renaming away without recreating, or recreating outside the transaction, is still breaking', () => {
    const kept = checkSql(withLockTimeout('BEGIN;\nALTER TABLE events RENAME TO events_old;\nCOMMIT;'));
    assert.deepEqual(rules(kept), ['migration-breaking-rename']);
    const split = checkSql(withLockTimeout('ALTER TABLE events RENAME TO events_old;\nCREATE TABLE events (id int);'));
    assert.deepEqual(rules(split), ['migration-breaking-rename']);
  });

  test('statements built in a same-file helper are checked at each call, with literal arguments resolved', () => {
    const findings = checkCode(
      [
        'export class Rekey implements MigrationInterface {',
        '  async up(queryRunner: QueryRunner) {',
        '    await queryRunner.query("SET lock_timeout = \'5s\'");',
        "    await this.rekey(queryRunner, 'invoices');",
        "    await this.rekey(queryRunner, 'refunds');",
        '  }',
        '  private async rekey(runner: QueryRunner, table: string) {',
        '    await runner.query(`ALTER TABLE "${table}" ALTER COLUMN "account_id" SET NOT NULL`);',
        '    await runner.query(`ALTER TABLE "${table}" DROP COLUMN "user_id"`);',
        '  }',
        '}',
      ].join('\n'),
    );
    assert.deepEqual(
      findings.map((finding) => [finding.line, finding.ruleId, finding.contextualReason]),
      [
        [4, 'migration-set-not-null-scan', undefined],
        [4, 'migration-breaking-drop', undefined],
        [5, 'migration-set-not-null-scan', undefined],
        [5, 'migration-breaking-drop', undefined],
      ],
    );
    assert.match(findings[2].message, /`refunds\.account_id`/);
  });

  test('a function declared in the file is followed too; an unresolved table name is reported as contextual', () => {
    const findings = checkCode(
      [
        'async function enforce(queryRunner, table) {',
        '  await queryRunner.query(`ALTER TABLE "${table}" ALTER COLUMN "owner_id" SET NOT NULL`);',
        '}',
        'export class Enforce implements MigrationInterface {',
        '  async up(queryRunner: QueryRunner) {',
        '    await queryRunner.query("SET lock_timeout = \'5s\'");',
        '    for (const table of tables) await enforce(queryRunner, table);',
        '  }',
        '}',
      ].join('\n'),
    );
    assert.deepEqual(rules(findings), ['migration-set-not-null-scan']);
    assert.equal(findings[0].line, 7);
    assert.match(reasonOf(findings[0]), /table name is interpolated/);
  });

  test('data statements produce no findings', () => {
    assert.deepEqual(rules(checkSql('INSERT INTO t VALUES (1);\nUPDATE t SET a = 2;\nDELETE FROM t WHERE a = 3;')), []);
  });
});
