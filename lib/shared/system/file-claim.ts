import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { errorCode } from './error-code.js';

const claimName = /^(\d+)-[0-9a-f-]{36}\.lock$/;

export class FileClaimBusy extends Error {}

function ownsLiveProcess(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return errorCode(error) !== 'ESRCH';
  }
}

function busy(claim: string): FileClaimBusy {
  return new FileClaimBusy(
    `Another Loadwise operation is already in progress. If no other Loadwise run is active, delete its claim file ${claim} and retry.`,
  );
}

// A live process can pause indefinitely. Leave ambiguous PID reuse to the operator.
export function assertDeadOwner(name: string, claim: string): void {
  const owner = claimName.exec(name);
  if (!owner || ownsLiveProcess(Number(owner[1]))) throw busy(claim);
}

const maxOwnerBytes = 64;

function currentOwner(claim: string): string | undefined {
  const info = fs.lstatSync(claim, { throwIfNoEntry: false });
  if (!info) return;
  if (!info.isFile() || info.size > maxOwnerBytes || info.nlink !== 1) throw busy(claim);
  const descriptor = fs.openSync(claim, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK);
  try {
    const opened = fs.fstatSync(descriptor);
    if (!opened.isFile() || opened.dev !== info.dev || opened.ino !== info.ino || opened.nlink !== 1) throw busy(claim);
    const buffer = Buffer.alloc(maxOwnerBytes + 1);
    const count = fs.readSync(descriptor, buffer, 0, buffer.length, 0);
    if (count !== info.size || count !== opened.size) throw busy(claim);
    return buffer.toString('utf8', 0, count);
  } finally {
    fs.closeSync(descriptor);
  }
}

function acquire(claim: string): string {
  const owner = `${process.pid}-${randomUUID()}.lock`;
  fs.writeFileSync(claim, owner, { flag: 'wx', mode: 0o600 });
  return owner;
}

function release(claim: string, owner: string): void {
  if (currentOwner(claim) === owner) fs.rmSync(claim, { force: true });
}

function removeDeadClaim(claim: string, owner: string, recovery: string): void {
  const collector = acquire(recovery);
  try {
    if (currentOwner(claim) === owner) fs.unlinkSync(claim);
  } finally {
    release(recovery, collector);
  }
}

function reclaimDeadOwner(claim: string): void {
  // A collector can itself crash. Verify the entire chain, then reclaim from the last collector inward.
  const stale = new Map<string, { claim: string; recovery: string }>();
  let target = claim;
  for (;;) {
    const owner = currentOwner(target);
    if (owner === undefined) break;
    assertDeadOwner(owner, target);
    if (stale.has(owner)) throw busy(target);
    const recovery = path.join(path.dirname(claim), '.loadwise-recover-' + owner);
    stale.set(owner, { claim: target, recovery });
    target = recovery;
  }
  for (const [owner, entry] of [...stale].reverse()) {
    removeDeadClaim(entry.claim, owner, entry.recovery);
  }
}

export function withFileClaim<Result>(directory: string, filename: string, run: () => Result): Result {
  const claim = path.join(directory, filename);
  try {
    reclaimDeadOwner(claim);
  } catch (error) {
    if (errorCode(error) === 'EEXIST' || errorCode(error) === 'ENOENT') throw busy(claim);
    throw error;
  }
  let owner: string;
  try {
    owner = acquire(claim);
  } catch (error) {
    // Exclusive creation cannot lose a prior claim. ENOENT here means the parent is missing.
    if (errorCode(error) === 'EEXIST') throw busy(claim);
    throw error;
  }
  try {
    return run();
  } finally {
    release(claim, owner);
  }
}
