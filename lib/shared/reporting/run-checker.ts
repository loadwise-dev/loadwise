import { spawnChecker } from './spawn-checker.js';
import { goEngineSelected } from '../system/go-binary.js';
import { cachedCheckerRun } from '../js-engine-fallback.js';
import type { ChildRun } from '../types/checker-run.js';

// Runs a command of the CLI as a child. Only the TypeScript engine's reports are worth replaying from the scan cache.
function runChecker(args: readonly string[], cwd = process.cwd()): Promise<ChildRun> {
  if (!goEngineSelected()) return cachedCheckerRun(args, cwd);
  return spawnChecker(args, cwd);
}

export { runChecker };
