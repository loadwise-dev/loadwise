import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { cliEntryPath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';
import { stubs } from './helpers.js';

const preamble = [
  "import express from 'express';",
  'declare function sink(value: unknown): void;',
  'const app = express();',
];

function route(helpers: string[], body: string): string {
  return [...preamble, ...helpers, `app.get('/items', (req, res) => { ${body} });`].join('\n');
}

test('standalone and shared security JSON identify only the limited taint scan', (context) => {
  const source = route(
    [
      'declare const prisma: { $queryRawUnsafe(text: string): Promise<unknown> };',
      'const level5 = (value: string) => value;',
      'const level4 = (value: string) => level5(value);',
      'const level3 = (value: string) => level4(value);',
      'const level2 = (value: string) => level3(value);',
      'const level1 = (value: string) => level2(value);',
    ],
    'prisma.$queryRawUnsafe(level1(req.query.x));',
  );
  // The taint rules are hidden by default, and a hidden rule is not run.
  const cwd = tempProject(
    context,
    withReviewFirstOptIn({
      ...stubs.express,
      'index.ts': source,
      'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true, types: [] }, include: ['index.ts'] }),
    }),
  );
  function scan(args: string[]) {
    const run = spawnSync(process.execPath, [cliEntryPath, ...args, '--json'], {
      cwd,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.equal(run.status, 0, run.stderr);
    assert.match(run.stderr, /taint analysis stopped at the call-chain depth limit/);
    return JSON.parse(run.stdout);
  }
  const standalone = scan(['sec']);
  const combined = scan(['check', '--only', 'perf,sec']);
  assert.deepEqual(standalone.taintCoverage, { status: 'incomplete', callDepth: 1, helperSize: 0, callSiteCap: 0 });
  assert.deepEqual(combined.security.taintCoverage, standalone.taintCoverage);
  assert.equal(combined.performance.taintCoverage, undefined);
});
