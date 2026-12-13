import assert from 'node:assert/strict';
import test from 'node:test';
import { setImmediate as nextTurn } from 'node:timers/promises';
import { createFailureNotice } from '../../lib/editor/failure-notice.js';

test('a rejected scan warning can retry, but a rejected Show Output action cannot repeat a delivered warning', async () => {
  let warnings = 0;
  let outputRequests = 0;
  const notify = createFailureNotice(
    {
      window: {
        async showWarningMessage<Action extends { title: string }>(_message: string, ...actions: Action[]) {
          warnings++;
          if (warnings === 1) throw new Error('Warning delivery failed');
          return actions[0];
        },
      },
      async sendNotification() {
        outputRequests++;
        throw new Error('Output unavailable');
      },
    },
    () => true,
  );
  const folder = { root: process.cwd(), name: 'shop' };
  notify(folder);
  notify(folder);
  assert.equal(warnings, 1, 'concurrent failures share one in-flight warning');
  await nextTurn();
  notify(folder);
  await nextTurn();
  assert.equal(warnings, 2);
  assert.equal(outputRequests, 1);
  notify(folder);
  assert.equal(warnings, 2);
});
