import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { parseCheckArgs } from '../../lib/shared/check-args.js';
import { CliUsageError } from '../../lib/shared/system/sentry.js';
import { tempProject } from './temp-project.js';

test('help and help check behave like the corresponding help flags', (context) => {
  const cwd = tempProject(context, {});
  const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [cli, ...args], { cwd, encoding: 'utf8', windowsHide: true });
  for (const command of [[], ['check']]) {
    const expected = run(...command, '--help');
    for (const prefix of [[], ['--concurrency', '2'], ['--concurrency=off', '--report-crashes']]) {
      const result = run(...prefix, 'help', ...command);
      assert.equal(result.status, 0, result.stderr);
      assert.equal(result.stdout, expected.stdout);
    }
  }
});

test('watch preserves repeated checker selectors and gives file arguments a scope hint', (context) => {
  const root = tempProject(context, { 'app.ts': '' });
  const check = (...args: string[]) => parseCheckArgs(['--watch', ...args, root]).selected.map(({ name }) => name);
  assert.deepEqual(check('--only', 'rel', '--only=performance'), ['perf', 'rel']);
  assert.deepEqual(check('--skip', 'perf', '--skip=rel'), check('--skip=perf,rel'));
  assert.throws(() => check('--only', 'bad', '--only=rel'), /Unknown --only name/);
  assert.throws(() => parseCheckArgs([path.join(root, 'app.ts')]), /folder.*--changed-since/);
});

test('watch and TUI reject incompatible formats and empty checker selections as usage errors', (context) => {
  const root = tempProject(context);
  const invalidOptions = [
    ['--watch', '--open', '--json'],
    ['--watch', '--confidence', '--format', 'text'],
    ['--watch', '--only='],
    ['--tui', '--skip=perf,rel,maint,sec,a11y'],
  ];
  for (const options of invalidOptions) {
    assert.throws(() => parseCheckArgs([...options, root]), CliUsageError, options.join(' '));
  }
});
