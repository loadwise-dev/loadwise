import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { errorCode } from '../system/error-code.js';

const claimName = /^(\d+)-[0-9a-f-]{36}\.lock$/;

export class ReversalLockBusy extends Error {}

function ownsLiveProcess(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return errorCode(error) !== 'ESRCH';
  }
}

// A live process can pause indefinitely. Leave ambiguous PID reuse to the operator.
function withReversalLock<Result>(directory: string, runId: string, run: () => Result): Result {
  const prefix = runId + '.reversal-';
  const current = `${prefix}${process.pid}-${randomUUID()}.lock`;
  const claim = path.join(directory, current);
  // Publishing a unique claim before checking peers lets a later contender see any run that
  // already entered. Dead claims have unique names and can be removed without touching new claims.
  fs.writeFileSync(claim, '', { flag: 'wx', mode: 0o600 });
  try {
    for (const name of fs.readdirSync(directory)) {
      if (name === current || !name.startsWith(prefix)) continue;
      const peer = path.join(directory, name);
      const owner = claimName.exec(name.slice(prefix.length));
      if (!owner || ownsLiveProcess(Number(owner[1])))
        throw new ReversalLockBusy(
          `Another Loadwise operation is already in progress. If no other Loadwise run is active, delete its claim file ${peer} and retry.`,
        );
      fs.rmSync(peer, { force: true });
    }
    return run();
  } finally {
    fs.rmSync(claim, { force: true });
  }
}

export { withReversalLock };
