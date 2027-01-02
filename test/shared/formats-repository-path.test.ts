import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { repositoryPathFor } from '../../lib/shared/formats/finding-location.js';
import { renderReports } from '../../lib/shared/formats/index.js';
import { actionSummary } from '../../lib/shared/reporting/action-summary.js';
import type { Finding } from '../../lib/shared/types.js';
import type { ReportEntry } from '../../lib/shared/types/report-formats.js';
import { tempProject } from './temp-project.js';

test('reports retain findings with malformed Unicode paths without pointing fixes at a different file', (context) => {
  const root = tempProject(context, { '\uFFFD.ts': 'old', '📁.ts': 'valid' });
  const file = '\uD800.ts';
  const change = { file, line: 1, before: 'old', after: 'new' };
  const findings = [
    { ruleId: 'missing', message: 'Unusable path', file, fix: { changes: [change] } },
    { ruleId: 'valid', message: 'Valid path', file: '📁.ts', related: [{ file, line: 1 }] },
  ];
  const entries: ReportEntry[] = [{ pillar: 'performance', root, report: { findings } }];
  const [missing, valid] = JSON.parse(renderReports('sarif', entries)).runs[0].results;
  assert.equal(missing.locations[0].physicalLocation.artifactLocation.uri, 'package.json');
  assert.equal(missing.fixes, undefined);
  assert.equal(valid.locations[0].physicalLocation.artifactLocation.uri, encodeURIComponent('📁.ts'));
  assert.equal(valid.relatedLocations, undefined);
  const html = renderReports('html', entries);
  assert.match(html, /Unusable path/);
  assert.ok(html.includes(encodeURIComponent('📁.ts')));
});

test('a report resolves each file it names once, however many findings point at it', (context) => {
  const repository = tempProject(context, { 'src/a.ts': '', 'src/b.ts': '' });
  fs.mkdirSync(path.join(repository, '.git'));
  const repositoryPath = repositoryPathFor(repository);
  const realpath = context.mock.method(fs.realpathSync, 'native');
  const findingsPerFile = 50;
  const names: string[] = [];
  for (let index = 0; index < findingsPerFile; index++) {
    names.push(repositoryPath('src/a.ts'), repositoryPath(path.join(repository, 'src', 'b.ts')));
  }
  assert.deepEqual(new Set(names), new Set(['src/a.ts', 'src/b.ts']));
  assert.equal(realpath.mock.callCount(), 2);
});

test('CI reports use the workspace root for package paths and fallback files in archives', (context) => {
  const workspace = tempProject(context, { 'app/src/a.ts': '' });
  const root = path.join(workspace, 'app');
  const entries: ReportEntry[] = [
    {
      pillar: 'performance',
      root,
      workspace,
      report: {
        findings: [
          { ruleId: 'source', file: 'src/a.ts', message: 'Source' },
          { ruleId: 'project', message: 'Project' },
        ],
        skippedFiles: 1,
      },
    },
  ];
  const problems = JSON.parse(renderReports('gitlab', entries));
  assert.deepEqual(
    problems.map((problem: { location: { path: string } }) => problem.location.path),
    ['app/src/a.ts', 'package.json', 'package.json'],
  );
  const checkstyle = renderReports('checkstyle', entries);
  assert.match(checkstyle, /<file name="app\/src\/a\.ts">/);
  assert.match(checkstyle, /<file name="package\.json">/);
  assert.match(renderReports('github', entries), /file=package\.json,line=1,title=project/);
  const [run] = JSON.parse(renderReports('sarif', entries)).runs;
  assert.equal(run.results[1].locations[0].physicalLocation.artifactLocation.uri, 'package.json');
});

test('GitHub only resolves locations that survive impact ranking and display limits', (context) => {
  const findings: Finding[] = Array.from({ length: 109 }, () => ({
    file: 'src/common.ts',
    ruleId: 'source',
    message: 'Source',
    impactLevel: 'low',
  }));
  findings.push({ file: 'src/hidden.ts', ruleId: 'hidden', message: 'Hidden', impactLevel: 'low' });
  findings.push({ file: 'src/last.ts', ruleId: 'priority', message: 'Important', impactLevel: 'high' });
  const root = tempProject(context, { 'src/common.ts': '', 'src/last.ts': '', 'src/hidden.ts': '' });
  const skippedFiles = [{ file: 'src/skipped.ts', reason: 'Skipped' }];
  const entries: ReportEntry[] = [{ pillar: 'performance', root, report: { findings, skippedFiles } }];
  const realpath = context.mock.method(fs.realpathSync, 'native');
  const sourceLookups = () =>
    realpath.mock.calls.filter(({ arguments: [file] }) => String(file).endsWith('.ts')).length;
  const annotations = renderReports('github', entries);
  assert.match(annotations, /^::warning file=src\/last\.ts,/);
  assert.match(annotations, /102 more annotations are not shown/);
  assert.match(annotations, /same filters and comparison base, choosing --format json instead of --format github/);
  assert.doesNotMatch(annotations, /job summary|code scanning/);
  assert.equal(sourceLookups(), 2);
  realpath.mock.resetCalls();
  const summary = actionSummary(entries);
  assert.match(summary, /priority \| src\/last\.ts \| high/);
  assert.match(summary, /11 more findings not listed/);
  assert.equal(sourceLookups(), 2);
});

test('CI exporters resolve each source once even with repeated findings', (context) => {
  const root = tempProject(context, { 'src/example.ts': '' });
  const findings = Array.from({ length: 5 }, () => ({ file: 'src/example.ts', ruleId: 'source', message: 'Source' }));
  const entries: ReportEntry[] = [{ pillar: 'reliability', root, report: { findings } }];
  const realpath = context.mock.method(fs.realpathSync, 'native');
  for (const format of ['gitlab', 'checkstyle']) {
    realpath.mock.resetCalls();
    const output = renderReports(format, entries);
    assert.equal(output.match(/Source/g)?.length, findings.length);
    const resolvedFiles = realpath.mock.calls.filter(({ arguments: [file] }) => String(file).endsWith('.ts'));
    assert.equal(resolvedFiles.length, 1);
  }
});
