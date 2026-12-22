// The mysql and Prisma raw-text fixes build from the node at the reported position, which is the SQL
// text argument, not the callee.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { innermostNodeAt } from '../../lib/shared/fix/site-fix-syntax.js';
import injection from '../../lib/security/site-fixes/injection.js';
import { lintWithoutTypes, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

function fixAtFinding(source: string, ruleId: string) {
  const finding = lintWithoutTypes(source, stubs.express).find(
    (candidate: LocatedFinding) => candidate.ruleId === ruleId,
  );
  assert.ok(finding, `no ${ruleId} finding`);
  const sourceFile = ts.createSourceFile('route.ts', source, ts.ScriptTarget.Latest, true);
  const offset = sourceFile.getPositionOfLineAndCharacter(finding.line - 1, finding.column - 1);
  const builder = injection[ruleId];
  assert.ok(builder, `no ${ruleId} fix`);
  return builder({
    finding,
    node: innermostNodeAt(ts, sourceFile, offset),
    sourceFile,
    text: source,
    load: () => null,
  });
}

function route(statement: string, preamble: string) {
  return [
    "import express from 'express';",
    preamble,
    'const app = express();',
    "app.get('/x', (req, res) => {",
    statement,
    '});',
  ].join('\n');
}

test('a reported mysql query text gets the placeholder fix', () => {
  const source = route(
    'pool.query(`SELECT id FROM users WHERE name = ${req.query.name}`);',
    "import mysql from 'mysql2';\nconst pool = mysql.createPool({});",
  );
  const fix = fixAtFinding(source, 'mysql-dynamic-query-text');
  assert.ok(fix?.edits?.some((edit) => edit.text === '"SELECT id FROM users WHERE name = ?", [req.query.name]'));
});

test('a reported Prisma unsafe raw query gets the tagged-template fix', () => {
  const source = route(
    'prisma.$queryRawUnsafe(`SELECT id FROM users WHERE id = ${req.params.id}`);',
    'declare const prisma: { $queryRawUnsafe(text: string): Promise<unknown> };',
  );
  const fix = fixAtFinding(source, 'prisma-raw-unsafe-dynamic');
  assert.ok(
    fix?.edits?.some((edit) => edit.text === 'prisma.$queryRaw`SELECT id FROM users WHERE id = ${req.params.id}`'),
  );
});

test('Prisma tagged templates keep explicit result types', () => {
  const source = route(
    'prisma.$queryRawUnsafe<Array<User>>(`SELECT id FROM users WHERE id = ${req.params.id}`);',
    'declare const prisma: { $queryRawUnsafe<T>(text: string): Promise<T> };',
  );
  const edit = fixAtFinding(source, 'prisma-raw-unsafe-dynamic')?.edits?.[0];
  assert.equal(edit?.text, 'prisma.$queryRaw<Array<User>>`SELECT id FROM users WHERE id = ${req.params.id}`');
});

test('parameterization replaces the entire parenthesized SQL argument', () => {
  const source = route(
    'pool.query((`SELECT id FROM users WHERE name = ${req.query.name}`));',
    "import mysql from 'mysql2';\nconst pool = mysql.createPool({});",
  );
  const edit = fixAtFinding(source, 'mysql-dynamic-query-text')?.edits?.[0];
  assert.ok(edit);
  assert.ok(
    (source.slice(0, edit.start) + edit.text + source.slice(edit.end)).includes(
      'pool.query("SELECT id FROM users WHERE name = ?", [req.query.name]);',
    ),
  );
});

test('interpolations within quoted SQL patterns cannot be replaced by bound parameters', () => {
  for (const quote of ["'", '"']) {
    const query = '`SELECT id FROM users WHERE name LIKE ' + quote + '%${req.query.name}%' + quote + '`';
    const mysql = route(`pool.query(${query});`, "import mysql from 'mysql2';\nconst pool = mysql.createPool({});");
    const prisma = route(
      `prisma.$queryRawUnsafe(${query});`,
      'declare const prisma: { $queryRawUnsafe(text: string): Promise<unknown> };',
    );
    assert.equal(fixAtFinding(mysql, 'mysql-dynamic-query-text'), undefined);
    assert.equal(fixAtFinding(prisma, 'prisma-raw-unsafe-dynamic'), undefined);
  }
});
test('optional Prisma clients and calls cannot become tagged templates', () => {
  for (const callee of ['prisma?.client.$queryRawUnsafe', 'prisma?.$queryRawUnsafe', 'prisma.$executeRawUnsafe?.']) {
    const source = route(
      callee + '(`SELECT id FROM users WHERE id = ${req.params.id}`);',
      'declare const prisma: any;',
    );
    assert.equal(fixAtFinding(source, 'prisma-raw-unsafe-dynamic'), undefined, callee);
  }
});

test('a comma expression supplies one MySQL value', () => {
  const source = route(
    'pool.query(`SELECT id FROM users WHERE name = ${audit(), req.query.name}`);',
    "import mysql from 'mysql2';\nconst pool = mysql.createPool({});",
  );
  const edit = fixAtFinding(source, 'mysql-dynamic-query-text')?.edits?.[0];
  assert.equal(edit?.text, '"SELECT id FROM users WHERE name = ?", [(audit(), req.query.name)]');
});

test('existing MySQL question marks can consume new bindings even inside literals', () => {
  for (const sql of ["SELECT '?' FROM users WHERE id = ${req.query.id}", 'SELECT ${req.query.id} WHERE name = ?']) {
    const source = route(
      'pool.query(`' + sql + '`);',
      "import mysql from 'mysql2';\nconst pool = mysql.createPool({});",
    );
    assert.equal(fixAtFinding(source, 'mysql-dynamic-query-text'), undefined, sql);
  }
});
