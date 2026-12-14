import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { parseReport } from '../types/cli-report.js';
import { tempDirectory } from '../shared/temp-project.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { loadPolicy } from '../../lib/maintainability/project.js';
import { scan } from '../../lib/maintainability/scan.js';
import { scanChangedFiles } from '../../lib/maintainability/scan-changed.js';
import { configuredLimits } from '../../lib/maintainability/quality/limits.js';
import { loadSettings } from '../../lib/shared/config.js';
import type { Finding } from '../../lib/shared/types.js';

const source = [
  'export class Example {',
  '  first() {}',
  '  // excluded from line limits',
  '  second() {}',
  '}',
  'export function nested(one, two, three) {',
  '  if (one) { if (two) { three(); } }',
  '}',
].join('\n');

const warn = (options: Record<string, number>) => ({ level: 'warn', options });
const strictRules = {
  'long-parameter-list': warn({ maxParams: 2 }),
  'deep-control-flow': warn({ maxDepth: 1 }),
  'high-branch-complexity': warn({ maxComplexity: 2 }),
  'large-module': warn({ maxLines: 6 }),
  'large-class': warn({ maxMethods: 1, maxLines: 3 }),
};

function ruleIds(findings: Finding[], file: string): string[] {
  return findings
    .filter((finding) => finding.file === file && Object.hasOwn(strictRules, finding.ruleId))
    .map((finding) => finding.ruleId)
    .sort();
}

test('maint applies config-relative thresholds, inclusive maxima and legacy fallbacks in every scan mode', async (context) => {
  const root = tempDirectory(context, 'maint-thresholds-');
  const project = path.join(root, 'pkg');
  fs.mkdirSync(project);
  const files = ['strict.js', 'boundary.js', 'class-lines.js'];
  for (const file of files) fs.writeFileSync(path.join(project, file), source);
  const filename = path.join(root, 'loadwise.config.json');
  const policySection = { limits: { longParameterCount: 1, largeModuleLines: 50, largeClassMembers: 50 } };
  const config = {
    maintainability: policySection,
    rules: strictRules,
    overrides: [
      { files: ['pkg/class-lines.js'], rules: { 'large-class': warn({ maxMethods: 2 }) } },
      {
        files: ['pkg/boundary.js'],
        rules: {
          'long-parameter-list': warn({ maxParams: 3 }),
          'deep-control-flow': warn({ maxDepth: 2 }),
          'high-branch-complexity': warn({ maxComplexity: 3 }),
          'large-module': warn({ maxLines: 7 }),
          'large-class': warn({ maxMethods: 2, maxLines: 4 }),
        },
      },
    ],
  };
  fs.writeFileSync(filename, JSON.stringify(config));
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  function runCli() {
    const result = spawnSync(process.execPath, [bin, 'maint', project, '--loadwise-config', filename, '--json'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.ok(result.stdout, result.stderr);
    return parseReport(result.stdout).findings;
  }
  const expectedLocations = {
    'deep-control-flow': [7, 14],
    'high-branch-complexity': [6, 17],
    'long-parameter-list': [6, 17],
    'large-module': [1, 1],
    'large-class': [1, 14],
  };
  function verify(findings: Finding[]) {
    const strictFindings = findings.filter(
      (finding) => finding.file === 'strict.js' && Object.hasOwn(strictRules, finding.ruleId),
    );
    assert.equal(strictFindings.length, Object.keys(expectedLocations).length);
    assert.deepEqual(
      Object.fromEntries(strictFindings.map((finding) => [finding.ruleId, [finding.line, finding.column]])),
      expectedLocations,
    );
    assert.deepEqual(ruleIds(findings, 'boundary.js'), []);
    const classFinding = findings.find(
      (finding) => finding.file === 'class-lines.js' && finding.ruleId === 'large-class',
    );
    assert.deepEqual([classFinding?.line, classFinding?.column], [1, 14]);
    assert.match(classFinding?.message ?? '', /4 lines of code \(limit 3/);
  }
  verify(runCli());
  const policy = loadPolicy(undefined, policySection);
  policy.limitsFor = configuredLimits(loadSettings({ directory: project, explicit: filename }), project, policy.limits);
  verify((await scanChangedFiles(project, policy, files)).findings);
  context.mock.method(os, 'availableParallelism', () => 3);
  verify((await scan(project, policy, { parallelFrom: 1 })).findings);
  fs.writeFileSync(filename, JSON.stringify({ maintainability: policySection }));
  assert.deepEqual(ruleIds(runCli(), 'strict.js'), ['long-parameter-list']);
  fs.writeFileSync(filename, '{}');
  assert.deepEqual(ruleIds(runCli(), 'strict.js'), []);
});

test(
  'a polyglot failure during worker startup rejects the scan without an unhandled rejection',
  nativeOnly,
  async (context) => {
    const root = tempDirectory(context, 'maint-worker-polyglot-');
    context.mock.method(os, 'availableParallelism', () => 3);
    fs.writeFileSync(path.join(root, 'entry.js'), 'export {};');
    fs.writeFileSync(path.join(root, 'worker.py'), 'def worker(a, b, c, d, e, f): return a\n');
    const policy = loadPolicy();
    policy.limitsFor = (file) => {
      if (file === 'worker.py') throw new Error('Fixture polyglot threshold failure.');
      return policy.limits;
    };
    await assert.rejects(scan(root, policy, { parallelFrom: 1 }), /Fixture polyglot threshold failure/);
  },
);

test('a limit error on a later worker batch rejects the scan', async (context) => {
  const root = tempDirectory(context, 'maint-worker-limits-');
  context.mock.method(os, 'availableParallelism', () => 3);
  // Two workers exhaust their first 16-file batches before the final file is dispatched.
  const files = Array.from({ length: 33 }, (_, index) => `source-${String(index).padStart(3, '0')}.js`);
  for (const file of files) fs.writeFileSync(path.join(root, file), 'export {};');
  const policy = loadPolicy();
  policy.limitsFor = (file) => {
    if (file === files.at(-1)) throw new Error('Fixture threshold failure.');
    return policy.limits;
  };
  await assert.rejects(scan(root, policy, { parallelFrom: 1 }), /Fixture threshold failure/);
});

test('duplicate minimum syntax nodes preserves defaults and respects per-file overrides', async (context) => {
  const root = tempDirectory(context, 'maint-duplicate-threshold-');
  const files = ['loose-a.js', 'loose-b.js', 'strict.js'];
  for (const [index, file] of files.entries()) {
    fs.writeFileSync(
      path.join(root, file),
      `export function copy${index}(input) {
      const value = input.trim();
      if (!value) return '';
      return value.toLowerCase();
    }`,
    );
  }
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const filename = path.join(root, 'loadwise.config.json');
  function runCli() {
    return spawnSync(process.execPath, [bin, 'maint', root, '--json'], { cwd: root, encoding: 'utf8' });
  }
  const baseline = runCli();
  assert.ok(baseline.stdout, baseline.stderr);
  assert.deepEqual(
    parseReport(baseline.stdout).findings.filter(({ ruleId }) => ruleId === 'duplicate-implementation'),
    [],
  );

  fs.writeFileSync(
    filename,
    JSON.stringify({
      rules: { 'duplicate-implementation': warn({ minNodes: 12 }) },
      overrides: [{ files: ['strict.js'], rules: { 'duplicate-implementation': warn({ minNodes: 8192 }) } }],
    }),
  );
  const configured = runCli();
  assert.ok(configured.stdout, configured.stderr);
  const findings = parseReport(configured.stdout).findings.filter(
    ({ ruleId }) => ruleId === 'duplicate-implementation',
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].file, 'loose-a.js');
  assert.deepEqual([findings[0].line, findings[0].column], [1, 17]);
  const { related } = findings[0];
  assert.ok(Array.isArray(related));
  assert.deepEqual(
    related.map(({ file }) => file),
    ['loose-b.js'],
  );

  for (const minNodes of [0, 8193, 12.5]) {
    fs.writeFileSync(filename, JSON.stringify({ rules: { 'duplicate-implementation': warn({ minNodes }) } }));
    const invalid = runCli();
    assert.equal(invalid.status, 2);
    assert.match(invalid.stderr, /minNodes.*(must be >= 1|must be <= 8192|must be a integer)/);
  }
});
