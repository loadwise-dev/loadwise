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

function busy(claim: string): ReversalLockBusy {
  return new ReversalLockBusy(
    `Another Loadwise operation is already in progress. If no other Loadwise run is active, delete its claim file ${claim} and retry.`,
  );
}

// A live process can pause indefinitely. Leave ambiguous PID reuse to the operator.
function assertDeadOwner(name: string, claim: string): void {
  const owner = claimName.exec(name);
  if (!owner || ownsLiveProcess(Number(owner[1]))) throw busy(claim);
}

const maxOwnerBytes = 64;

function currentOwner(claim: string): string | undefined {
  const info = fs.lstatSync(claim, { throwIfNoEntry: false });
  if (!info) return;
  if (!info.isFile() || info.size > maxOwnerBytes) throw busy(claim);
  return fs.readFileSync(claim, 'utf8');
}

function reclaimDeadOwner(claim: string): void {
  const owner = currentOwner(claim);
  if (owner === undefined) return;
  assertDeadOwner(owner, claim);
  // Serialize recovery for this specific dead owner. A later collector must never unlink a new owner's claim.
  const recovery = path.join(path.dirname(claim), '.loadwise-recover-' + owner);
  fs.writeFileSync(recovery, '', { flag: 'wx', mode: 0o600 });
  try {
    if (currentOwner(claim) === owner) fs.unlinkSync(claim);
  } finally {
    fs.unlinkSync(recovery);
  }
}

function withReversalLock<Result>(directory: string, runId: string, run: () => Result): Result {
  const prefix = runId + '.reversal-';
  const current = prefix + 'active.lock';
  const claim = path.join(directory, current);
  const owner = `${process.pid}-${randomUUID()}.lock`;
  try {
    reclaimDeadOwner(claim);
    fs.writeFileSync(claim, owner, { flag: 'wx', mode: 0o600 });
  } catch (error) {
    if (errorCode(error) === 'EEXIST' || errorCode(error) === 'ENOENT') throw busy(claim);
    throw error;
  }
  try {
    // Older clients publish their PID claims directly in the project folder.
    for (const name of fs.readdirSync(directory)) {
      if (name === current || !name.startsWith(prefix)) continue;
      const peer = path.join(directory, name);
      assertDeadOwner(name.slice(prefix.length), peer);
      fs.rmSync(peer, { force: true });
    }
    return run();
  } finally {
    if (currentOwner(claim) === owner) fs.rmSync(claim, { force: true });
  }
}

export { withReversalLock };
