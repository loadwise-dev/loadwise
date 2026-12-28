import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { before, describe, test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';

import { ensureLoaded, parseStatements, splitStatements } from '../../lib/performance/sql/pg-parser.js';
import * as performanceChangedLines from '../../lib/shared/reporting/changed-findings.js';
import { parseChangedRanges } from '../../lib/shared/changed-lines.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function temporaryRepository(context: TestContext) {
  const directory = fs.realpathSync(tempDirectory(context, 'loadwise-improve-sql-'));
  git(directory, 'init', '-q', '-b', 'main');
  return directory;
}

function git(cwd: string, ...args: string[]) {
  return execFileSync('git', ['-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', ...args], {
    cwd,
    encoding: 'utf8',
    stdio: ['pipe', 'pipe', 'pipe'],
  });
}

function write(root: string, name: string, text: string) {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
}

// Windows cannot create a file named with `"`, so the name is staged straight into the index.
function stageUnusualName(root: string, name: string, text: string) {
  const blob = execFileSync('git', ['hash-object', '-w', '--stdin'], { cwd: root, input: text, encoding: 'utf8' });
  git(root, '-c', 'core.protectNTFS=false', 'update-index', '--add', '--cacheinfo', `100644,${blob.trim()},${name}`);
}

const statementTexts = (sql: string) => splitStatements(sql).map(({ start, end }) => sql.slice(start, end));

describe('pg statement splitter', () => {
  before(ensureLoaded);

  test('keeps a BEGIN ATOMIC routine body, including CASE ... END, in one statement', () => {
    const routine =
      'CREATE OR REPLACE FUNCTION sign_of(value int) RETURNS int LANGUAGE sql\n' +
      'BEGIN ATOMIC\n  SELECT CASE WHEN value > 0 THEN 1 ELSE 0 END;\n  SELECT 2;\nEND';
    const procedure = 'CREATE PROCEDURE touch() LANGUAGE sql BEGIN ATOMIC UPDATE t SET n = n + 1; END';
    const sql = `${routine};\n${procedure};\nCREATE TABLE t (id int);`;
    assert.deepEqual(statementTexts(sql), [routine, procedure, 'CREATE TABLE t (id int)']);
    const parsed = parseStatements(sql);
    assert.deepEqual(
      parsed.map((statement) => [statement.kind, statement.error]),
      [
        ['CreateFunctionStmt', undefined],
        ['CreateFunctionStmt', undefined],
        ['CreateStmt', undefined],
      ],
    );
  });

  test('a transaction BEGIN ... END still splits at every semicolon', () => {
    const sql = 'BEGIN; CREATE TABLE begin_log (id int); END; SELECT 1;';
    assert.deepEqual(statementTexts(sql), ['BEGIN', 'CREATE TABLE begin_log (id int)', 'END', 'SELECT 1']);
  });

  test('dollar quotes, E strings and nested comments hide their semicolons', () => {
    const sql = "SELECT E'a\\';b', $x$ ; $x$ /* outer /* inner ; */ still ; */; SELECT 2;";
    assert.equal(statementTexts(sql).length, 2);
  });
});

describe('--changed-since migrations', () => {
  function enforcedFiles(root: string) {
    const run = spawnSync(
      process.execPath,
      [bin, 'rel', 'migrations', '--changed-since', 'main', '--dialect', 'postgres', '--json'],
      {
        cwd: root,
        encoding: 'utf8',
      },
    );
    const report: { findings: Finding[] } = JSON.parse(run.stdout);
    const enforced = report.findings.filter((finding) => !finding.contextualReason);
    return [...new Set(enforced.map((finding) => finding.file))];
  }

  const drops = Array.from({ length: 20 }, (_, index) => `ALTER TABLE t DROP COLUMN c${index};`).join('\n') + '\n';

  function renamedMigration(context: TestContext, edit: string) {
    const root = temporaryRepository(context);
    write(root, 'migrations/001_old.sql', drops);
    write(root, 'migrations/002_kept.sql', 'ALTER TABLE t DROP COLUMN kept;\n');
    git(root, 'add', '.');
    git(root, 'commit', '-q', '-m', 'base');
    git(root, 'checkout', '-q', '-b', 'feature');
    git(root, 'mv', 'migrations/001_old.sql', 'migrations/001_new.sql');
    write(root, 'migrations/001_new.sql', drops + edit);
    git(root, 'commit', '-q', '-am', 'rename');
    return root;
  }

  test('a renamed and edited migration is enforced under its new path', (context) => {
    assert.deepEqual(enforcedFiles(renamedMigration(context, 'ALTER TABLE t DROP COLUMN added;\n')), [
      'migrations/001_new.sql',
    ]);
  });

  test('a migration renamed without edits stays unenforced', (context) => {
    assert.deepEqual(enforcedFiles(renamedMigration(context, '')), []);
  });
});

describe('changed lines with quoted git paths', () => {
  const unusualName = 'src/we"ird.ts';

  test('diff parsing reads C-quoted file headers', () => {
    const diff = [
      'diff --git "a/src/we\\"ird.ts" "b/src/we\\"ird.ts"',
      '--- "a/src/we\\"ird.ts"',
      '+++ "b/src/we\\"ird.ts"',
      '@@ -1 +1,2 @@',
      'diff --git "a/caf\\303\\251 x.ts" "b/caf\\303\\251 x.ts"',
      '--- "a/caf\\303\\251 x.ts"',
      '+++ "b/caf\\303\\251 x.ts"\t',
      '@@ -3 +3 @@',
    ].join('\n');
    const changed = parseChangedRanges(diff);
    assert.deepEqual(changed.get(unusualName), [[1, 2]]);
    assert.deepEqual(changed.get('café x.ts'), [[3, 3]]);
  });

  test('performance --staged finds a staged file whose name git quotes', (context) => {
    const root = temporaryRepository(context);
    write(root, 'plain.ts', 'export const plain = 1;\n');
    git(root, 'add', '.');
    git(root, 'commit', '-q', '-m', 'base');
    stageUnusualName(root, unusualName, 'export const one = 1;\nexport const two = 2;\n');

    const changed = performanceChangedLines.collectChangedLines({ staged: true }, root);
    const key = performanceChangedLines.fileKey(path.join(root, unusualName));
    assert.deepEqual([...changed.keys()], [key]);
    assert.deepEqual(changed.get(key), [[1, Infinity]]);
  });

  test('maintainability --staged finds a staged file whose name git quotes', (context) => {
    const root = temporaryRepository(context);
    write(root, 'package.json', '{}');
    git(root, 'add', '.');
    git(root, 'commit', '-q', '-m', 'base');
    // Git quotes a non-ASCII name in its diff headers.
    write(
      root,
      'src/café.js',
      'export function read(a, b, c, d, e, f, g, h) {\n  return [a, b, c, d, e, f, g, h];\n}\n',
    );
    git(root, 'add', '.');

    const run = spawnSync(process.execPath, [bin, 'maint', '--staged', '--all-findings', '--json', '.'], {
      cwd: root,
      encoding: 'utf8',
    });
    const report: { findings: Finding[] } = JSON.parse(run.stdout);
    assert.ok(
      report.findings.some((finding) => finding.file?.endsWith('café.js')),
      run.stdout + run.stderr,
    );
  });

  test('diff parsing reads C-quoted headers and keeps plain ones', () => {
    const diff = [
      'diff --git "a/tab\\there.js" "b/tab\\there.js"',
      '--- "a/tab\\there.js"',
      '+++ "b/tab\\there.js"',
      '@@ -2 +2,3 @@',
      'diff --git a/plain name.js b/plain name.js',
      '--- a/plain name.js',
      '+++ b/plain name.js\t',
      '@@ -1 +1 @@',
    ].join('\n');
    const changes = parseChangedRanges(diff);
    assert.deepEqual(changes.get('tab\there.js'), [[2, 4]]);
    assert.deepEqual(changes.get('plain name.js'), [[1, 1]]);
  });
});
