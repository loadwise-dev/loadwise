import assert from 'node:assert/strict';
import test from 'node:test';
import { adviceSentences, recommendationText } from '../../lib/editor/inline-recommendation.js';

const lodashAdvice = "Import individual functions (e.g. `import debounce from 'lodash/debounce'`) or use `lodash-es`.";
const queueAdvice =
  'Running work directly inside a handler risks timeouts. Offload it to a background job queue (e.g. BullMQ) or a worker thread.';
const codeSpanAdvice = "Use `ready ? 'a' : 'b'` once. Then drop the helper.";

test('pre-split diagnostic messages still produce numbered steps', () => {
  const advice = 'The lookup repeats.\nBatch it.\nKeep the order.';
  assert.deepEqual(adviceSentences(advice), { reason: 'The lookup repeats.', steps: ['Batch it.', 'Keep the order.'] });
  assert.equal(recommendationText({ advice }), 'The lookup repeats.  ① Batch it.  ② Keep the order.');
});

test('advice stays whole after e.g. and inside code spans', () => {
  assert.equal(recommendationText({ advice: lodashAdvice }), lodashAdvice);
  assert.deepEqual(adviceSentences(queueAdvice), {
    reason: 'Running work directly inside a handler risks timeouts.',
    steps: ['Offload it to a background job queue (e.g. BullMQ) or a worker thread.'],
  });
  assert.equal(
    recommendationText({ advice: codeSpanAdvice }),
    "Use `ready ? 'a' : 'b'` once.  ① Then drop the helper.",
  );
  assert.equal(recommendationText({ advice: 'See i.e. `x` for details.' }), 'See i.e. `x` for details.');
});
