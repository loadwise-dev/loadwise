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
  assert.equal(sourceLookups(), 2);
  realpath.mock.resetCalls();
  const summary = actionSummary(entries);
  assert.match(summary, /priority \| src\/last\.ts \| high/);
  assert.match(summary, /11 more findings not listed/);
  assert.equal(sourceLookups(), 2);
});
