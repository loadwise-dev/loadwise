import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function write(root: string, name: string, text: string) {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
}

function git(root: string, ...args: string[]) {
  execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.com', ...args], { cwd: root, stdio: 'ignore' });
}

function rel(cwd: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, 'rel', ...args], { cwd, encoding: 'utf8' });
}

// Every level refers to the next one from each of its properties, so the expanded size grows as width ** levels.
function fanDocument(width: number, levels = 9) {
  const schemas: Record<string, unknown> = {};
  for (let level = 0; level < levels; level++) {
    const properties: Record<string, unknown> = {};
    for (let index = 0; index < width; index++) {
      properties['p' + index] =
        level === levels - 1 ? { type: 'string' } : { $ref: '#/components/schemas/L' + (level + 1) };
    }
    schemas['L' + level] = { type: 'object', properties };
  }
  const schema = { $ref: '#/components/schemas/L0' };
  const response = { description: 'ok', content: { 'application/json': { schema } } };
  return JSON.stringify({
    openapi: '3.0.0',
    info: { title: 't', version: '1' },
    paths: { '/a': { get: { responses: { 200: response } } } },
    components: { schemas },
  });
}

test('oversized references and unparseable SDL leave the contract comparison incomplete', (context) => {
  const root = tempDirectory(context, 'perf-schema-contracts-');
  git(root, 'init', '-q');
  write(root, 'openapi.json', fanDocument(2));
  write(root, 'schema.graphql', 'type Query { a: Int }\n');
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'old');
  write(root, 'openapi.json', fanDocument(6));
  write(root, 'schema.graphql', 'type Query { a: }\n');
  const result = rel(root, 'contracts', '--changed-since', 'HEAD');
  assert.equal(result.status, 2, result.stdout + result.stderr);
  assert.match(result.stderr, /Skipped openapi\.json: incomplete OpenAPI comparison: .*too large to compare/);
  assert.match(result.stderr, /schema\.graphql/);
});

const dropColumn = (column: string) => `ALTER TABLE orders DROP COLUMN ${column};\n`;

test('a manifest with unexpected field types does not abort migration discovery', (context) => {
  for (const manifest of ['{"prisma":{"schema":5}}', '{"dependencies":"pg"}']) {
    const root = tempDirectory(context, 'perf-schema-manifest-');
    write(root, 'package.json', manifest);
    write(root, 'migrations/001_a.sql', dropColumn('note'));
    const result = rel(root, 'migrations');
    assert.equal(result.status, 2, manifest);
    assert.match(result.stderr, /Cannot tell the database dialect/, manifest);
  }
});

test('test fixtures are checked only when named, and a directive naming no rule is reported', (context) => {
  const root = tempDirectory(context, 'perf-schema-fixtures-');
  write(root, 'package.json', '{"dependencies":{"pg":"1"}}');
  write(root, 'migrations/001_a.sql', '-- loadwise-reviewed migration-drop-column -- intended\n' + dropColumn('note'));
  write(root, 'test/fixtures/migrations/002_b.sql', dropColumn('other'));
  const discovered = rel(root, 'migrations', '--json');
  assert.equal(JSON.parse(discovered.stdout).scannedFiles, 1, discovered.stderr);
  assert.match(discovered.stderr, /`loadwise-reviewed migration-drop-column` names no migration rule/);
  const named = rel(root, 'migrations', '--json', 'test/fixtures/migrations');
  assert.equal(JSON.parse(named.stdout).scannedFiles, 1, named.stderr);
  assert.match(named.stdout, /test\/fixtures\/migrations\/002_b\.sql/);
});
