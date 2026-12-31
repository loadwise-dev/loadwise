import { randomInt } from 'node:crypto';
import { setTimeout as delay } from 'node:timers/promises';
import { ReversalLockBusy } from '../shared/fix/reversal-lock.js';
import { isTransientFileError } from '../shared/system/atomic-write.js';

const retryDelaysMs = [10, 20, 40, 80, 160, 320];

// Release the claim before waiting. A competing writer may publish while this operation sleeps.
export async function retryEditorWrite<Result>(write: () => Result): Promise<Result> {
  for (let attempt = 0; ; attempt++) {
    try {
      return write();
    } catch (error) {
      const busy = error instanceof ReversalLockBusy;
      if (!busy && !isTransientFileError(error)) throw error;
      const wait = retryDelaysMs[attempt];
      if (!wait && busy) throw new Error('Retry after the other editor finishes. ' + error.message);
      if (!wait) throw error;
      await delay(wait + randomInt(wait));
    }
  }
}
