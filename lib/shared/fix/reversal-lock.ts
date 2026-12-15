import fs from 'node:fs';
import path from 'node:path';
import { assertDeadOwner, FileClaimBusy, withFileClaim } from '../system/file-claim.js';

function withReversalLock<Result>(directory: string, runId: string, run: () => Result): Result {
  const prefix = runId + '.reversal-';
  const current = prefix + 'active.lock';
  return withFileClaim(directory, current, () => {
    // Older clients publish their PID claims directly in the project folder.
    for (const name of fs.readdirSync(directory)) {
      if (name === current || !name.startsWith(prefix)) continue;
      const peer = path.join(directory, name);
      assertDeadOwner(name.slice(prefix.length), peer);
      fs.rmSync(peer, { force: true });
    }
    return run();
  });
}

export { FileClaimBusy as ReversalLockBusy, withReversalLock };
