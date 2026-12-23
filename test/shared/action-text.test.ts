import assert from 'node:assert/strict';
import test from 'node:test';
import { actionText } from '../../lib/shared/reporting/action-summary.js';
import type { ReportEntry } from '../../lib/shared/types/report-formats.js';

test('only Actions log text breaks workflow delimiters', (context) => {
  const original = process.env.GITHUB_ACTIONS;
  context.after(() => {
    if (original === undefined) delete process.env.GITHUB_ACTIONS;
    else process.env.GITHUB_ACTIONS = original;
  });
  const finding = { file: '##[test].ts', line: 1, ruleId: 'example', message: 'std::string\n  :: text' };
  const entries: ReportEntry[] = [{ pillar: 'performance', root: '.', report: { findings: [finding] } }];
  process.env.GITHUB_ACTIONS = 'false';
  const plain = actionText(entries);
  assert.ok(plain.includes('##[test].ts'));
  assert.match(plain, /\n\s*:: text/);
  process.env.GITHUB_ACTIONS = 'true';
  const log = actionText(entries);
  assert.ok(log.includes('##\uFFFD[test].ts'));
  assert.match(log, /\n\uFFFD\s*:: text/);
  assert.ok(log.includes('std::string'));
  assert.equal(finding.file, '##[test].ts');
});
