import { packageRoot } from '../../shared/package-root.js';
import { EngineInstallError, resolveEngineBinary } from '../../shared/system/engine-binary.js';
import { CliUsageError } from '../../shared/system/sentry.js';

const engineVariable = 'LOADWISE_ENGINE';
const goEngineName = 'go';
const jsEngineName = 'js';

/** Engine choice reaches every checker process of the run through the environment. */
function selectGoEngine(enabled = true): void {
  process.env[engineVariable] = enabled ? goEngineName : jsEngineName;
}

/** A missing or mismatched engine reaches the user as a usage error: its message is the fix, a stack is not. */
function asUsageError<Located>(locate: () => Located): Located {
  try {
    return locate();
  } catch (error) {
    if (error instanceof EngineInstallError) throw new CliUsageError(error.message);
    throw error;
  }
}

function goEngineSelected(environment: NodeJS.ProcessEnv = process.env): boolean {
  const selected = environment[engineVariable];
  if (selected === jsEngineName) return false;
  if (selected === goEngineName) return true;
  if (selected) return false;
  return asUsageError(() => resolveEngineBinary({ packageRoot, environment, cwd: process.cwd() })) !== undefined;
}

/** The engine a report names for a scan the JS planner runs: the Go engine when it scans the planned programs. */
function plannedScanEngine(): 'go' | 'js' {
  return goEngineSelected() ? goEngineName : jsEngineName;
}

function engineBinary(cwd = process.cwd()): string {
  return asUsageError(() => resolveEngineBinary({ packageRoot, environment: process.env, cwd }, true));
}

export { engineBinary, goEngineName, goEngineSelected, plannedScanEngine, selectGoEngine };
