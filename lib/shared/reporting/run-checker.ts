import { spawnChecker } from './spawn-checker.js';
import { cachedRun } from '../analysis/scan-cache.js';
import type { ChildRun } from '../types/checker-run.js';

// An unchanged project replays the stored report; see scan-cache.ts for what invalidates it.
function runChecker(args: readonly string[], cwd = process.cwd()): Promise<ChildRun> {
  return cachedRun(args, cwd, (receiveFingerprint, sourceWatch, workingTreeListing) =>
    spawnChecker(args, cwd, receiveFingerprint, sourceWatch, undefined, workingTreeListing),
  );
}

export { runChecker };
