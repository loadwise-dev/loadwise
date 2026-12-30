import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { parseJsonFile } from '../../lib/shared/system/read-json.js';
import { auditLabels, auditReports } from '../../scripts/audit-corpus-labels.js';
import { parseArgs, readLabels, readManifest } from '../../scripts/score-corpus.js';
import { hashLabelLine } from '../../scripts/score-corpus-label-code.js';
import type { Label, ScanUnit } from '../../scripts/score-corpus-metrics.js';
import { tempDirectory } from './temp-project.js';

const item = (line: number) => ({ ruleId: 'prisma-query-in-loop', file: 'main.ts', line });
const label = (line: number, verdict = 'tp'): Label => ({ ...item(line), verdict, pillar: 'perf', note: 'reviewed' });
const result: ScanUnit = { repo: 'example', pillar: 'perf', findings: [] };

test('the audit reports unresolved labels separately from scored misses', () => {
  const report = auditLabels([{ ...result, findings: [item(10)] }], { example: [label(10), label(10, 'fp')] });
  assert.equal(report.scoredLabels, 0);
  assert.equal(report.ambiguousLabels.length, 2);
  assert.deepEqual(report.discrepancies, []);
});

test('a shifted positive is preserved at its current line and excluded from nearby candidates', (context) => {
  const sourceDir = tempDirectory(context);
  fs.writeFileSync(path.join(sourceDir, 'main.ts'), 'changed();\ncurrent();\n');
  const report = auditLabels([{ ...result, sourceDir, findings: [item(2), item(10)] }], {
    example: [{ ...label(1), code: hashLabelLine('current();') }, label(3), label(10, 'fp')],
  });
  assert.deepEqual(report.discrepancies, [
    { repo: 'example', ...label(10, 'fp'), outcome: 'fp', preserveLines: [2] },
    { repo: 'example', ...label(3), outcome: 'missed', contextualReasons: [], nearbyLines: [] },
  ]);
});

test('nearby lines are hints only and never count as exact matches', () => {
  const findings = [
    item(54),
    item(52),
    item(52),
    item(49),
    item(51),
    item(48),
    { ...item(50), contextualReason: 'review input size' },
    { ...item(53), contextualReason: 'another location' },
    { ...item(47), ruleId: 'another-rule' },
    { ...item(47), file: 'elsewhere.ts' },
  ];
  const labels = { example: [label(50), label(51, 'missed'), label(49, 'fp'), label(60, 'fp')] };
  const report = auditLabels([{ ...result, findings }], labels);
  assert.equal(report.scoredLabels, 4);
  assert.equal(report.checkers.perf.missed, 1);
  assert.equal(report.checkers.perf.tp, 1);
  assert.equal(report.checkers.perf.fp, 1);
  assert.deepEqual(report.discrepancies, [
    { repo: 'example', ...label(49, 'fp'), outcome: 'fp', preserveLines: [51] },
    {
      repo: 'example',
      ...label(50),
      outcome: 'missed',
      contextualReasons: ['review input size'],
      nearbyLines: [48, 52],
    },
  ]);
  assert.deepEqual(
    auditLabels([{ ...result, findings: [...findings].reverse() }], { example: [...labels.example].reverse() }),
    report,
  );
});

test('audit uses the scorer path resolver and omits unscored and unparsed labels', () => {
  const unit: ScanUnit = {
    ...result,
    findings: [{ ...item(12), file: '/repo/main.ts' }, item(9)],
    resolveFile: (file) => (file.startsWith('/repo/') ? file.slice(6) : undefined),
    unparsedFiles: new Set(['broken.ts']),
  };
  const labels = {
    example: [label(10, 'missed'), { ...label(12), file: 'broken.ts' }, { ...label(1), pillar: 'rel' }],
  };
  const report = auditLabels([unit], labels);
  assert.equal(report.scoredLabels, 1);
  assert.deepEqual(report.discrepancies, [
    { repo: 'example', ...label(10, 'missed'), outcome: 'missed', contextualReasons: [], nearbyLines: [12] },
  ]);
});

test('the audit requires a saved run and rejects flags for scans and writes', async () => {
  await assert.rejects(auditReports([]), /--from/);
  await assert.rejects(auditReports(['--from', '   ']), /--from/);
  await assert.rejects(auditReports(['--from', 'reports', '--write-scores']), /--from/);
  await assert.rejects(auditReports(['--from', 'reports', '--corpus', 'repos']), /--from/);
});

test('holdout reports use separate pins and cannot update or compare the training baseline', async (context) => {
  const directory = tempDirectory(context);
  const args = ['--holdout', '--from', directory];
  const original = readManifest().repos;
  const independent = readManifest(true).repos;
  const originalUrls = new Set(original.map(({ url }) => url));
  for (const repo of independent) assert.ok(!originalUrls.has(repo.url));
  for (const flag of ['--scorecard', '--write-scores', '--strict'])
    assert.throws(() => parseArgs([...args, flag]), /--holdout/);
  assert.throws(() => parseArgs(['--holdout']), /--corpus/);
  const labels = readLabels(
    independent.map(({ name }) => name),
    true,
  );
  const repo = independent.find(({ name }) => labels[name].some(({ pillar }) => pillar === 'perf'));
  assert.ok(repo);
  const report = { performance: { engine: 'js', scannedFiles: 1, findings: [] } };
  fs.writeFileSync(path.join(directory, repo.name + '.perf.json'), JSON.stringify(report));
  const result = await auditReports(args);
  assert.equal(result.scanned, 1);
  assert.equal(result.scoredLabels, labels[repo.name].filter(({ pillar }) => pillar === 'perf').length);
  await assert.rejects(auditReports(['--from', directory]), /No usable saved reports/);
});

test('saved reports are read without writes and missing coverage remains visible', async (context) => {
  const directory = tempDirectory(context);
  const args = ['--from', directory];
  await assert.rejects(auditReports(args), /No usable saved reports/);
  const { repos } = parseJsonFile<{ repos: { name: string }[] }>(packagePath('bench', 'corpus', 'manifest.json'));
  const filename = repos[0].name + '.perf.json';
  const contents = JSON.stringify({ performance: { engine: 'js', scannedFiles: 1, findings: [] } });
  fs.writeFileSync(path.join(directory, filename), contents);
  const result = await auditReports(args);
  assert.equal(result.scanned, 1);
  assert.ok(result.skipped.length > 0);
  assert.match(result.warnings.join(' '), /Missing corpus-run.json/);
  assert.deepEqual(fs.readdirSync(directory), [filename]);
  assert.equal(fs.readFileSync(path.join(directory, filename), 'utf8'), contents);
});
