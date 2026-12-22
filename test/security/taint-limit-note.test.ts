import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { cliEntryPath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';
import test, { mock } from 'node:test';
import { sinkArgument, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { createTaint } from '../../lib/security/taint/index.js';
import { recordTaintLimit, takeTaintLimitNote, withTaintLimits } from '../../lib/security/taint/limits.js';
import { noteTaintLimits } from '../../lib/security/taint-limit-note.js';
import { resetCoverageNotes } from '../../lib/shared/reporting/coverage-notes.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const preamble = [
  "import express from 'express';",
  'declare function sink(value: unknown): void;',
  'const app = express();',
];

function route(helpers: string[], body: string): string {
  return [...preamble, ...helpers, `app.get('/items', (req, res) => { ${body} });`].join('\n');
}

// Scans the source the way the security analyzer does, then ends the scan; returns what reached stderr.
function stderrOfScan(source: string): string[] {
  resetCoverageNotes();
  const errors = mock.method(console, 'error', () => undefined);
  try {
    withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
      createTaint(program).trace(sinkArgument(sourceFile), 'sql');
    });
    noteTaintLimits();
    noteTaintLimits();
    return errors.mock.calls.map((call) => String(call.arguments[0]));
  } finally {
    errors.mock.restore();
  }
}

test('a helper chain deeper than the summary limit prints the taint limit note once', () => {
  const source = route(
    [
      'const level4 = (value: string) => value;',
      'const level3 = (value: string) => level4(value);',
      'const level2 = (value: string) => level3(value);',
      'const level1 = (value: string) => level2(value);',
    ],
    'sink(level1(req.query.x));',
  );
  const notes = stderrOfScan(source);
  assert.equal(notes.length, 1);
  assert.match(notes[0], /^Note: taint analysis stopped at the call-chain depth limit 1 time;/);
});

test('limits reached by several programs are totalled in one note without keeping the programs', () => {
  const deepChain = route(
    [
      'const level4 = (value: string) => value;',
      'const level3 = (value: string) => level4(value);',
      'const level2 = (value: string) => level3(value);',
      'const level1 = (value: string) => level2(value);',
    ],
    'sink(level1(req.query.x));',
  );
  takeTaintLimitNote();
  for (let scan = 0; scan < 3; scan++) {
    withProgram(deepChain, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
      createTaint(program).trace(sinkArgument(sourceFile), 'sql');
    });
  }
  assert.match(takeTaintLimitNote()?.message ?? '', /call-chain depth limit 3 times;/);
  assert.equal(takeTaintLimitNote(), undefined);
});

test('a project within the taint limits prints no note', () => {
  const notes = stderrOfScan(route(['const clean = (value: string) => value;'], 'sink(clean(req.query.x));'));
  assert.deepEqual(notes, []);
});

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

test('aborted and concurrent scans keep independent taint limits even on a reused program', async () => {
  const { program, node } = withProgram('export {};', {}, (program, node) => ({ program, node }));
  assert.throws(
    () =>
      withTaintLimits(() => {
        recordTaintLimit(program, 'helperSize', node);
        throw new Error('cancelled');
      }),
    /cancelled/,
  );
  const first = withTaintLimits(async () => {
    recordTaintLimit(program, 'helperSize', node);
    await Promise.resolve();
    recordTaintLimit(program, 'helperSize', node);
    return takeTaintLimitNote();
  });
  const second = withTaintLimits(async () => {
    recordTaintLimit(program, 'callDepth', node);
    await Promise.resolve();
    return takeTaintLimitNote();
  });
  assert.deepEqual((await first)?.coverage, { status: 'incomplete', helperSize: 1, callDepth: 0, callSiteCap: 0 });
  assert.deepEqual((await second)?.coverage, { status: 'incomplete', helperSize: 0, callDepth: 1, callSiteCap: 0 });
  assert.equal(
    withTaintLimits(() => takeTaintLimitNote()),
    undefined,
  );
});
