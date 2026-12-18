import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { spawnSync } from 'node:child_process';
import { parseReport } from '../types/cli-report.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const bin = path.join(import.meta.dirname, '../../bin/loadwise.js');

test('a one-shot scan loads the SQL parser, so raw SQL index rules report', (context) => {
  const root = tempDirectory(context, 'loadwise-raw-sql-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const files = {
    'node_modules/pg/package.json': '{ "name": "pg", "types": "index.d.ts" }',
    'node_modules/pg/index.d.ts':
      'export declare class Pool { query(text: string, values?: unknown[]): Promise<unknown>; }',
    'query.ts':
      "import { Pool } from 'pg';\ndeclare const pool: Pool;\n" +
      "export async function find(email: string) {\n  await pool.query('SELECT * FROM customers WHERE lower(email) = $1', [email]);\n}\n",
  };
  for (const [name, content] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), content);
  }
  const checked = spawnSync(process.execPath, [bin, 'perf', '--engine', 'js', '--json', path.join(root, 'query.ts')], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(checked.status, 1, checked.stderr);
  assert.deepEqual(
    parseReport(checked.stdout).findings.map(({ line, ruleId }) => [line, ruleId]),
    [
      [4, 'index-unusable-expression'],
      [4, 'sql-select-star-in-query'],
    ],
  );
});
