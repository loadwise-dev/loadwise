import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { tempDirectory } from '../shared/temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

// An installed package keeps today's type-based result even when its types do not resolve (pg
// without @types/pg), so installed projects report exactly what they did before the fallback.
test('the fallback stays off once the driver package is installed', (context) => {
  const directory = tempDirectory(context, 'loadwise-untyped-clients-');
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), JSON.stringify({ include: ['index.ts'] }));
  fs.writeFileSync(
    path.join(directory, 'index.ts'),
    `import { Pool } from 'pg';
const pool = new Pool();
export async function load(ids: string[]) {
  for (const id of ids) await pool.query('SELECT id FROM users WHERE id = $1', [id]);
}
`,
  );
  const scan = () => {
    const result = spawnSync(process.execPath, [bin, 'perf', '--json', '--include-contextual'], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_NO_CACHE: '1' },
    });
    // Exit code 1 means findings were reported.
    assert.ok(result.status === 0 || result.status === 1, result.stderr);
    return JSON.parse(result.stdout).findings.map((finding: Finding) => finding.ruleId);
  };
  assert.deepEqual(scan(), ['pg-query-in-loop']);
  fs.mkdirSync(path.join(directory, 'node_modules', 'pg'), { recursive: true });
  fs.writeFileSync(path.join(directory, 'node_modules', 'pg', 'package.json'), '{"name":"pg","main":"index.js"}');
  fs.writeFileSync(path.join(directory, 'node_modules', 'pg', 'index.js'), 'exports.Pool = class Pool {};\n');
  assert.deepEqual(scan(), []);
});
