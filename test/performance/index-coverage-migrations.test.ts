import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { showReviewFirst } from '../shared/show-review-first.js';
import type { Finding } from '../../lib/shared/types.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

const schema = `datasource db {
  provider = "postgresql"
}

model Account {
  id     Int    @id
  handle String
  email  String
  age    Int

  @@map("users")
}

model Member {
  id    Int    @id
  email String

  @@map("members")
}
`;

const reads = `import { PrismaClient } from '@prisma/client';
const db = new PrismaClient();
export function byHandle(handle: string) { return db.account.findMany({ where: { handle }, take: 10 }); }
export function byEmail(email: string) { return db.account.findMany({ where: { email }, take: 10 }); }
export function byAge(age: number) { return db.account.findMany({ where: { age }, take: 10 }); }
export function member(email: string) { return db.member.findMany({ where: { email }, take: 10 }); }
`;

function unindexedReadLines(context: TestContext, migrations: Record<string, string>) {
  const root = tempDirectory(context, 'loadwise-index-migrations-');
  const files = {
    'package.json': '{"dependencies":{"@prisma/client":"5"}}',
    'tsconfig.json': '{"compilerOptions":{"strict":true,"types":[]},"files":["reads.ts"]}',
    'schema.prisma': schema,
    'reads.ts': reads,
    ...migrations,
  };
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
  const args = showReviewFirst(['perf', '-p', 'tsconfig.json', '--json', '--include-contextual']);
  const result = spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8' });
  const report: { findings: Finding[] } = JSON.parse(result.stdout);
  return report.findings.filter((finding) => finding.ruleId === 'index-missing-filter').map((finding) => finding.line);
}

test('ADD COLUMN with UNIQUE is an index, and ADD UNIQUE is not mistaken for a column', (context) => {
  const lines = unindexedReadLines(context, {
    'migrations/001.sql': [
      'ALTER TABLE users ADD COLUMN IF NOT EXISTS handle text UNIQUE, ADD COLUMN age int;',
      'ALTER TABLE users ADD UNIQUE (email);',
    ].join('\n'),
  });
  assert.deepEqual(lines, [5, 6]);
});

test('a table changed through an unread unique builder has an unknown index set', (context) => {
  const knex = `exports.up = (knex) =>
  knex.schema.alterTable('members', (table) => {
    table.string('email').unique();
  });
exports.down = (knex) => knex.schema.alterTable('members', () => {});`;
  const lines = unindexedReadLines(context, { 'migrations/001-knex.js': knex });
  assert.deepEqual(lines, [3, 4, 5]);
});
