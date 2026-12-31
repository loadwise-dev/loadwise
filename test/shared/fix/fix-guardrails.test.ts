import assert from 'node:assert/strict';
import test from 'node:test';
import { formatSarif } from '../../../lib/shared/formats/sarif.js';
import type { Finding } from '../../../lib/shared/types.js';
import { tempProject } from '../temp-project.js';

test('explicit selection stays out of SARIF replacements', (context) => {
  const file = 'source.ts';
  const lines = ['first();', 'second();', 'third();'];
  const root = tempProject(context, { [file]: lines.join('\n') });
  const findings: Finding[] = lines.map((before, index) => ({
    ruleId: 'fixture',
    file,
    line: index + 1,
    column: 1,
    message: 'Test finding.',
    impactLevel: 'medium',
    fix: {
      requiresExplicitSelection: index === 0,
      changes: [{ file, line: index + 1, before, after: 'replaced();' }],
    },
  }));
  const [run] = JSON.parse(formatSarif([{ pillar: 'security', root, report: { findings } }])).runs;
  assert.equal(run.results[0].fixes, undefined);
  assert.equal(run.results[1].fixes.length, 1);
});
