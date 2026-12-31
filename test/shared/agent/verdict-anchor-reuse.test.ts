import assert from 'node:assert/strict';
import test from 'node:test';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';
import { enableHistory, saveVerdicts, verdictHistory } from './save-verdicts.js';
import type { ReviewOutcome } from './save-verdicts.js';

isolateHistory();

const script = 'src/load.ts';
const source = [
  'export function load(ids: string[]) {',
  '  const rows = fetchAll(',
  '    ids,',
  '    { limit: 10 },',
  '  );',
  '  return rows;',
  '}',
].join('\r\n');

function review(id: string, line: number, column?: number): ReviewOutcome & { line: number } {
  return {
    checker: 'perf',
    ruleId: 'array-repeated-find',
    file: script,
    id,
    line,
    column,
    status: 'deferred',
    evidence: 'This lookup is under review.',
  };
}

test('saved decisions keep singleton statement ordinals and stable receipts', (context) => {
  const reviews = [review('first', 2, 3), review('argument', 3, 5), review('options', 4, 7), review('return', 6)];
  const project = () => {
    const root = tempProject(context, { [script]: source });
    enableHistory(root);
    return root;
  };
  const fingerprints = (root: string) =>
    verdictHistory(root, 'perf').reviews.map(({ lineHash, contextHash }) => ({ lineHash, contextHash }));
  // A decision saved alone has the ordinal of a statement's only line; saving several lines together keeps it.
  const alone = reviews.flatMap((decision) => {
    const root = project();
    saveVerdicts(root, [decision]);
    return fingerprints(root);
  });
  assert.ok(alone[1]?.contextHash);
  const root = project();
  assert.equal(saveVerdicts(root, reviews), reviews.length);
  assert.deepEqual(fingerprints(root), alone);
  assert.equal(saveVerdicts(root, reviews), 0);
});
