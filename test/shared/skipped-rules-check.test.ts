import assert from 'node:assert/strict';
import childProcess, { spawnSync } from 'node:child_process';
import { EventEmitter } from 'node:events';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { runHiddenRulesVariable } from '../../lib/shared/check-watch-process.js';
import { watchCheck } from '../../lib/shared/check-watch.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const skip = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';
const strictPillars = ['performance', 'reliability', 'security'];

function fixture(context: TestContext): string {
  return tempProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] }),
    'package.json': JSON.stringify({ name: 'fixture', version: '1.0.0', private: true }),
    'slow.ts': fs.readFileSync(packagePath('examples/slow.ts'), 'utf8'),
    'jobs.ts': [
      "import { readFileSync } from 'node:fs';",
      'export function run(work: () => void) {',
      '  try {',
      '    work();',
      '  } catch {}',
      '}',
      '',
    ].join('\n'),
  });
}

function loadwise(root: string, runHiddenRules: boolean, ...args: string[]) {
  const env: NodeJS.ProcessEnv = { ...process.env, LOADWISE_AGENT: '0' };
  delete env.LOADWISE_SHOW_UNPROVEN_RULES;
  delete env.LOADWISE_NO_CACHE;
  if (runHiddenRules) env[runHiddenRulesVariable] = '1';
  else delete env[runHiddenRulesVariable];
  const run = spawnSync(process.execPath, [cli, 'check', ...args], {
    cwd: root,
    encoding: 'utf8',
    env,
    windowsHide: true,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

// Everything a default report shows, without the counts of hidden findings and the timings.
function shown(report: Record<string, Record<string, unknown>>) {
  return Object.fromEntries(
    Object.entries(report).map(([pillar, result]) => {
      if (typeof result !== 'object' || result === null) return [pillar, result];
      const { contextualFindingCount, skippedUnprovenRules, durationMs, timings, ...rest } = result;
      void [contextualFindingCount, skippedUnprovenRules, durationMs, timings];
      return [pillar, rest];
    }),
  );
}

test('a watch inherits the hidden-rule override only when explicitly set', async (context) => {
  const root = tempProject(context);
  const previousBinary = process.env.LOADWISE_ENGINE_BINARY;
  const previousOverride = process.env[runHiddenRulesVariable];
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  const worker = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
  const launch = context.mock.method(childProcess, 'spawn', () => worker);
  syncBuiltinESMExports();
  try {
    for (const override of [undefined, '1']) {
      if (override) process.env[runHiddenRulesVariable] = override;
      else delete process.env[runHiddenRulesVariable];
      const previous = new Set(process.rawListeners('SIGTERM'));
      const stopped = watchCheck({ directory: root, args: ['--json'], format: 'json', dependencyFiles: [] });
      const close = process.rawListeners('SIGTERM').find((handler) => !previous.has(handler));
      assert.ok(close);
      close.call(process, 'SIGTERM');
      worker.emit('close', 0, null);
      await stopped;
      assert.equal(launch.mock.calls.at(-1)?.arguments[2]?.env?.[runHiddenRulesVariable], override);
    }
  } finally {
    if (previousBinary === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previousBinary;
    if (previousOverride === undefined) delete process.env[runHiddenRulesVariable];
    else process.env[runHiddenRulesVariable] = previousOverride;
    launch.mock.restore();
    syncBuiltinESMExports();
  }
});

test('a default check on the Go engine shows what a run of every rule shows', { skip }, (context) => {
  const root = fixture(context);
  const pruned = loadwise(root, false, '--json');
  const unpruned = loadwise(root, true, '--json');
  assert.equal(pruned.code, unpruned.code, pruned.stderr);
  assert.notEqual(pruned.code, 2, pruned.stderr);
  const prunedReport = JSON.parse(pruned.stdout);
  const unprunedReport = JSON.parse(unpruned.stdout);
  assert.deepEqual(shown(prunedReport), shown(unprunedReport));
  assert.ok(strictPillars.some((pillar) => prunedReport[pillar].skippedUnprovenRules === true));
  for (const pillar of strictPillars) {
    assert.equal(unprunedReport[pillar].skippedUnprovenRules, undefined, pillar);
    assert.ok(
      (prunedReport[pillar].contextualFindingCount ?? 0) <= (unprunedReport[pillar].contextualFindingCount ?? 0),
      pillar,
    );
  }
  assert.ok(
    strictPillars.some(
      (pillar) =>
        (prunedReport[pillar].contextualFindingCount ?? 0) < (unprunedReport[pillar].contextualFindingCount ?? 0),
    ),
    'the fixture has hidden findings of unrun rules',
  );
  assert.equal(prunedReport.maintainability.skippedUnprovenRules, undefined);
  assert.equal(prunedReport.accessibility?.skippedUnprovenRules, undefined);
});

test(
  'a source outside the programs that does not parse is reported whether or not hidden rules run',
  { skip },
  (context) => {
    const root = fixture(context);
    fs.mkdirSync(path.join(root, 'tools'));
    fs.writeFileSync(path.join(root, 'tools', 'broken.ts'), 'export function run( {\n  try { work(); } catch {}\n');
    const pruned = loadwise(root, false, '--json');
    const unpruned = loadwise(root, true, '--json');
    assert.equal(pruned.code, unpruned.code, pruned.stderr);
    const unparsedNotes = (stderr: string) =>
      stderr.split(/\r?\n/).filter((line) => line.includes('Skipped that file, which does not parse.'));
    assert.ok(unparsedNotes(unpruned.stderr).length > 0, unpruned.stderr);
    assert.deepEqual(unparsedNotes(pruned.stderr), unparsedNotes(unpruned.stderr));
    assert.deepEqual(shown(JSON.parse(pruned.stdout)), shown(JSON.parse(unpruned.stdout)));
  },
);

test('default text output explains skipped rules once across checkers', { skip }, (context) => {
  const root = fixture(context);
  const pruned = loadwise(root, false);
  const unpruned = loadwise(root, true);
  assert.equal(pruned.code, unpruned.code, pruned.stderr);
  const skippedNotes = (text: string) =>
    text.split(/\r?\n/).filter((line) => line.includes('Unproven rules were not run'));
  assert.deepEqual(skippedNotes(pruned.stdout), [
    'Unproven rules were not run. Run loadwise check --all-findings to include them.',
  ]);
  assert.deepEqual(skippedNotes(unpruned.stdout), []);
  const withoutCounts = (text: string) =>
    text
      .split('\n')
      .filter((line) => !/hidden|lower-confidence|--all-findings/i.test(line))
      .map((line) => line.replaceAll(/\d+(\.\d+)?\s?m?s\b/g, '<time>'))
      .join('\n');
  assert.equal(withoutCounts(pruned.stdout), withoutCounts(unpruned.stdout));
});

test('all findings, a requested rule and the scan cache run every rule', { skip }, (context) => {
  const root = fixture(context);
  const everything = JSON.parse(loadwise(root, false, '--json', '--include-contextual').stdout);
  const reference = JSON.parse(loadwise(root, true, '--json', '--include-contextual').stdout);
  assert.deepEqual(shown(everything), shown(reference));
  for (const pillar of strictPillars) {
    assert.equal(everything[pillar].skippedUnprovenRules, undefined, pillar);
    assert.equal(everything[pillar].contextualFindingCount, reference[pillar].contextualFindingCount, pillar);
  }
  // The pruned scan above is cached; a scan of every rule must not reuse it.
  loadwise(root, false, '--json');
  const unpruned = JSON.parse(loadwise(root, true, '--json').stdout);
  for (const pillar of strictPillars) assert.equal(unpruned[pillar].skippedUnprovenRules, undefined, pillar);
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rules: { 'swallowed-error': 'warn' } }));
  const requested = JSON.parse(loadwise(root, false, '--json').stdout);
  assert.ok(
    requested.reliability.findings.some(({ ruleId }: { ruleId: string }) => ruleId === 'swallowed-error'),
    'a rule set to warn runs and shows',
  );
});
