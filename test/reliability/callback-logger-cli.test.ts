import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import type { Finding } from '../../lib/shared/types.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

test('reviewed callback edit logs a rejected timer without assuming a class property is in scope', (context) => {
  const source = `class Worker {
  logger = console;
  start() {
    this.logger.info('started');
    setTimeout(async () => {
      await Promise.reject(new Error('timer failed'));
    }, 0);
  }
}
new Worker().start();
`;
  const root = optedInProject(context, {
    'main.ts': source,
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022' } }),
  });
  const file = path.join(root, 'main.ts');
  const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = (...args: string[]) =>
    spawnSync(process.execPath, args, {
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    });
  const command = (...args: string[]) => {
    const result = run(cli, ...args, '--json');
    assert.equal(result.status, 0, result.stderr);
    return JSON.parse(result.stdout);
  };
  const preview = command('fix', '--only', 'rel', '--apply');
  const item = preview.pendingReview.find((f: Finding) => f.ruleId === 'async-callback-unhandled-rejection');
  assert.ok(item);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  const applied = command('fix', '--only', 'rel', '--id', item.id);
  assert.deepEqual(
    applied.applied.map((f: Finding) => f.id),
    [item.id],
  );
  const result = run(file);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /Error: timer failed/);
  const fixed = fs.readFileSync(file);
  assert.deepEqual(command('rel').findings, []);
  assert.deepEqual(command('fix', '--only', 'rel', '--apply').applied, []);
  assert.deepEqual(fs.readFileSync(file), fixed);
});
