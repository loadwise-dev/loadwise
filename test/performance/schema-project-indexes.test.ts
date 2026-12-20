import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { appendPrismaSchemaFindings } from '../../lib/performance/cli/prisma-schema-findings.js';
import { migrationIndexes } from '../../lib/performance/schema/project-indexes.js';
import type { Finding } from '../../lib/shared/types.js';
import { requireEntry } from '../types/schema-lookups.js';
import type { FileMap } from '../types/project-files.js';
import { tempDirectory } from '../shared/temp-project.js';

// A throwaway project whose migrations folder holds the given files.
function projectWith(context: TestContext, files: FileMap) {
  const root = tempDirectory(context, 'project-indexes-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  for (const [name, contents] of Object.entries(files)) {
    const file = path.join(root, 'migrations', name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, contents);
  }
  return root;
}

test('Prisma index and foreign-key checks read each migration once per scan', (context) => {
  const root = projectWith(context, { '001.sql': 'CREATE INDEX by_author ON "Book" ("authorId");' });
  const migration = path.join(root, 'migrations', '001.sql');
  const schema = path.join(root, 'schema.prisma');
  const models = `datasource db {
  provider = "postgresql"
}
model Author {
  id Int @id
  books Book[]
  notes Note[]
}
model Book {
  id Int @id
  authorId Int
  author Author @relation(fields: [authorId], references: [id])
}
model Note {
  id Int @id
  authorId Int
  author Author @relation(fields: [authorId], references: [id])
}`;
  fs.writeFileSync(schema, models);
  const reads = context.mock.method(fs, 'readFileSync');
  const countReads = (filename: string) => reads.mock.calls.filter((call) => call.arguments[0] === filename).length;
  const findings: Finding[] = [];
  appendPrismaSchemaFindings({ findings }, [root]);
  assert.deepEqual(
    findings.map(({ ruleId }) => ruleId),
    ['index-missing-foreign-key'],
  );
  assert.match(findings[0].message, /Note\.authorId/);
  assert.equal(countReads(migration), 1);
  assert.equal(countReads(schema), 1);

  fs.writeFileSync(schema, models.replace('model Note {', 'model Note {\n  @@index([authorId])'));
  const refreshed: Finding[] = [];
  appendPrismaSchemaFindings({ findings: refreshed }, [root]);
  assert.deepEqual(refreshed, []);
  assert.equal(countReads(migration), 2);
  assert.equal(countReads(schema), 2);
});

test('Goose and dbmate rollback sections do not remove forward indexes', (context) => {
  const root = projectWith(context, {
    '001.sql': 'CREATE TABLE users (email text, KEY by_email (email));\n-- +goose Down\nDROP TABLE users;',
    '002.sql': 'CREATE INDEX by_name ON accounts(name);\n-- migrate:down\nDROP INDEX by_name;',
  });
  const tables = migrationIndexes(root);
  const email = requireEntry(tables, 'users').indexes[0];
  assert.equal(email.keys[0].column, 'email');
  assert.equal(email.unique, false);
  assert.equal(requireEntry(tables, 'accounts').indexes[0].keys[0].column, 'name');
});

test('column types and KEY prefixes do not create indexes in CREATE or ALTER TABLE', (context) => {
  const root = projectWith(context, {
    '001.sql': [
      'CREATE TABLE items (key VARCHAR(255) NOT NULL, indexed VARCHAR(20), KEY by_item (indexed));',
      'CREATE TABLE records (label TEXT, keyword(30), INDEX DECIMAL(12, 2), KEY (label));',
      "ALTER TABLE records ADD key ENUM('a', 'b');",
      'ALTER TABLE items ADD INDEXED(30);',
      'ALTER TABLE items ADD INDEX `by_name` (indexed);',
      'ALTER TABLE records ADD KEY by_label (label);',
    ].join('\n'),
  });
  const tables = migrationIndexes(root);
  for (const [table, column] of [
    ['items', 'indexed'],
    ['records', 'label'],
  ]) {
    const indexes = requireEntry(tables, table).indexes;
    assert.deepEqual(
      indexes.map((index) => index.keys[0].column),
      [column, column],
    );
  }
});

test('an expression index does not mark its plain column as mentioned', (context) => {
  const root = projectWith(context, {
    '001_users.sql': 'CREATE UNIQUE INDEX "ux_users_email" ON users (lower("email"));',
  });
  const users = requireEntry(migrationIndexes(root), 'users');
  assert.equal(users.mentioned.has('email'), false);
  assert.equal(users.expressionColumns.has('email'), true);
  assert.equal(users.others.length, 1);
});

test('a later DROP INDEX removes the index, and a rollback step does not count', (context) => {
  const root = projectWith(context, {
    '001_init.sql': [
      'CREATE INDEX "AuditLog_entityType_entityId_idx" ON "AuditLog"("entityType", "entityId");',
      'CREATE INDEX "AuditLog_createdAt_idx" ON "AuditLog"("createdAt");',
      'CREATE INDEX "orders_status_idx" ON orders (status) WHERE paid;',
    ].join('\n'),
    '002_drop.sql': 'DROP INDEX IF EXISTS "public"."AuditLog_entityType_entityId_idx", "orders_status_idx";',
    '003_drop_constraint.sql': [
      'ALTER TABLE orders ADD CONSTRAINT "orders_code_key" UNIQUE (code);',
      'ALTER TABLE orders DROP CONSTRAINT "orders_code_key";',
    ].join('\n'),
    '004-Rollback.ts': `export class Rollback {
  async up(queryRunner) {
    await queryRunner.query('CREATE INDEX "orders_total_idx" ON orders (total)');
  }
  async down(queryRunner) {
    await queryRunner.query('DROP INDEX "orders_total_idx"');
    await queryRunner.query('CREATE INDEX "AuditLog_entityType_entityId_idx" ON "AuditLog"("entityType", "entityId")');
  }
}`,
  });
  const tables = migrationIndexes(root);
  const keysOf = (table: string) =>
    tables.get(table)?.indexes.map((index) => index.keys.map((key) => key.column)) ?? [];
  assert.deepEqual(keysOf('auditlog'), [['createdat']]);
  assert.deepEqual(keysOf('orders'), [['total']]);
  assert.equal(requireEntry(tables, 'orders').mentioned.has('status'), false);
});
