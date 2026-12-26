import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { parseSecReport, stubs } from './helpers.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const ruleId = 'regex-from-input';
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function route(...body: string[]) {
  return [
    "import express from 'express';",
    'declare const users: { find(filter: object): unknown };',
    'declare const RE2: new (pattern: string) => RegExp;',
    'declare function escapeRegExp(text: string): string;',
    'const app = express();',
    "app.get('/search', (req, res) => {",
    ...body,
    '});',
  ].join('\n');
}

test('the escaping fix turns a pattern search into a literal match, so it needs review', (context) => {
  const source = route("const pattern = new RegExp(req.query.q, 'i');", 'res.send(pattern.source);');
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-regex-fix-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true, maxRetries: 3 }));
  const files = {
    ...stubs.express,
    'tsconfig.json': '{"files":["app.ts"]}',
    'loadwise.config.json': reviewFirstOptInConfig,
    'app.ts': source,
  };
  for (const [name, content] of Object.entries(files)) {
    const file = path.join(directory, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content);
  }
  const run = (...args: string[]) => {
    const result = spawnSync(process.execPath, [cli, 'sec', ...args], { cwd: directory, encoding: 'utf8' });
    assert.ifError(result.error);
    return result;
  };
  const finding = parseSecReport(run('--json').stdout).findings.find((entry) => entry.ruleId === ruleId);
  assert.ok(finding?.fix && finding.id);
  assert.equal(finding.fix.requiresReview, true);
  assert.match(finding.fix.note ?? '', /literal match/);
  const bulk = run('--fix', '--yes');
  assert.equal(bulk.status, 0, bulk.stderr);
  assert.equal(fs.readFileSync(path.join(directory, 'app.ts'), 'utf8'), source);
  const single = run('--fix', '--only', finding.id);
  assert.equal(single.status, 0, single.stderr);
  const fixedSource = fs.readFileSync(path.join(directory, 'app.ts'), 'utf8');
  assert.match(fixedSource, /new RegExp\(String\(req\.query\.q\)\.replace\(/);
  assert.match(fixedSource, /Loadwise regex-from-input: The input is escaped, so it matches as literal/);
});
