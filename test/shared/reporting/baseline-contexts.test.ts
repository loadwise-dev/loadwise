import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { applyBaselineOptions } from '../../../lib/shared/reporting/baseline.js';
import type { BaselineDocument } from '../../../lib/shared/types/baseline.js';
import { tempProject } from '../temp-project.js';

test('a repeated line keeps all occurrences but only one copy of each sorted context', (context) => {
  const file = 'orders.ts';
  const source = 'function shipping() {\n  refresh();\n}\nfunction billing() {\n  refresh();\n}\n';
  const root = tempProject(context, { [file]: source });
  const findings = [5, 2, 5].map((line) => ({ ruleId: 'example', file, line, column: 3, message: 'Review' }));
  applyBaselineOptions({
    options: { writeBaseline: {} },
    pillar: 'performance',
    projectRoot: root,
    findings,
    absoluteFileOf: () => path.join(root, file),
  });
  const baseline: BaselineDocument = JSON.parse(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'));
  const entries = baseline.pillars.performance?.findings;
  assert.ok(entries);
  assert.equal(entries.length, 1);
  assert.equal(entries[0].count, findings.length);
  const contexts = entries[0].contexts;
  assert.ok(contexts);
  assert.equal(contexts.length, 2);
  assert.ok(contexts[0] < contexts[1]);
});

test('baseline aliases share one raw file read within a scan and refresh it on the next scan', (context) => {
  const file = 'report.sql';
  const root = tempProject(context, { [file]: 'SELECT 1;' });
  const source = path.join(root, file);
  const input = {
    pillar: 'performance' as const,
    projectRoot: root,
    idRoot: path.dirname(root),
    findings: [{ ruleId: 'example', file, line: 1, message: 'Review' }],
    absoluteFileOf: () => source,
  };
  const reads = context.mock.method(fs, 'readFileSync');
  const sourceReads = () => reads.mock.calls.filter(({ arguments: [filename] }) => filename === source).length;
  applyBaselineOptions({ ...input, options: { writeBaseline: {} } });
  assert.equal(sourceReads(), 1);
  fs.writeFileSync(source, 'SELECT 2;');
  const next = applyBaselineOptions({ ...input, options: { baseline: {} } });
  assert.equal(sourceReads(), 2);
  assert.ok(next && 'hidden' in next);
  assert.equal(next.hidden, 0);
  assert.equal(next.stale, 1);
});
