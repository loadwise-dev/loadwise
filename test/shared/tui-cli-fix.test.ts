import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { parseCheckArgs } from '../../lib/shared/check-args.js';
import { buildFixArgs, readFixResult } from '../../lib/shared/tui/fixes.js';
import type { Finding } from '../../lib/shared/types.js';
import { safeCollections } from './fix/safe-collections.js';
import { tempProject } from './temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

for (const count of [1, 2]) {
  test(`TUI ${count === 1 ? 'f' : 'F'} applies selected safe fixes through the checker CLI`, (context) => {
    const directory = tempProject(context, {
      'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] }),
      'orders.ts': safeCollections,
    });
    const run = (args: string[]) =>
      spawnSync(process.execPath, [cli, ...args], {
        cwd: directory,
        encoding: 'utf8',
        windowsHide: true,
        env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_TUI_SAFE_ONLY: '1' },
      });
    const scan = run(['check', '--only', 'perf', '--include-contextual', '--json']);
    assert.notEqual(scan.status, 2, scan.stderr);
    const findings: Finding[] = JSON.parse(scan.stdout).performance.findings;
    const ids = findings
      .filter((finding) => finding.ruleId === 'array-repeated-membership')
      .slice(0, count)
      .map((finding) => {
        assert.ok(finding.id);
        return finding.id;
      });
    assert.equal(ids.length, count);
    const options = parseCheckArgs([directory, '--tui', '--include-contextual']);
    const result = run(buildFixArgs('perf', ids, options));
    assert.deepEqual(readFixResult(result.stdout, ids).fixed, new Set(ids), result.stderr);
    const edited = fs.readFileSync(path.join(directory, 'orders.ts'), 'utf8');
    assert.equal(edited.match(/new Set\(/g)?.length, count);
    assert.match(edited, /\.\.\.labels/);
  });
}
