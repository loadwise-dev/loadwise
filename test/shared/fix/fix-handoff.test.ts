import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../../lib/shared/package-root.js';
import { tempDirectory } from '../temp-project.js';
import { reviewFirstOptInConfig } from '../show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

test('CLI handoff scans the selected checker and writes only its brief to stdout', (context) => {
  const directory = tempDirectory(context, 'loadwise-handoff-');
  // The security rule is hidden by default, so both configs opt in.
  const inputs = {
    'loadwise.config.json': reviewFirstOptInConfig,
    'custom config.json': reviewFirstOptInConfig,
    'tsconfig.json': '{"files":["connection.ts","slow.ts"]}',
    'connection.ts': 'export const config = { ssl: { rejectUnauthorized: false as const } };',
    'slow.ts': fs.readFileSync(packagePath('examples/slow.ts'), 'utf8'),
  };
  for (const [name, text] of Object.entries(inputs)) fs.writeFileSync(path.join(directory, name), text);
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'fix', '--handoff', ...args], { cwd: directory, encoding: 'utf8' });
  const result = run('security');
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /tls-verification-disabled/);
  assert.match(result.stdout, /connection\.ts:1:/);
  assert.doesNotMatch(result.stdout, /slow\.ts|## perf/);
  for (const mode of ['--yes', '--all']) {
    const scope =
      mode === '--all' ? ['.', '--config', 'custom config.json', '--rule', 'tls-verification-disabled'] : [];
    const fixed = spawnSync(process.execPath, [bin, 'fix', mode, 'security', ...scope], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '1' },
    });
    assert.equal(fixed.status, 0, fixed.stderr);
    assert.match(fixed.stdout, /For the coding agent running this fix/);
    const followUp = mode === '--all' ? " . --config 'custom config.json' --rule tls-verification-disabled" : '';
    assert.ok(fixed.stdout.includes('loadwise fix --handoff sec' + followUp + '`'));
    assert.doesNotMatch(fixed.stdout, /slow\.ts|--handoff perf/);
  }
  for (const args of [['--yes'], ['--all'], ['--recipe', 'missing.cjs']]) {
    const failed = run(...args);
    assert.equal(failed.status, 2);
    assert.match(failed.stderr, /read-only/);
    assert.equal(failed.stdout, '');
  }
  assert.deepEqual(fs.readdirSync(directory).sort(), Object.keys(inputs).sort());
  for (const [name, text] of Object.entries(inputs))
    assert.equal(fs.readFileSync(path.join(directory, name), 'utf8'), text);
});
