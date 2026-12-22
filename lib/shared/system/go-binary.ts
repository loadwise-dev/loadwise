import path from 'node:path';
import { engineRun, type GoCheck } from '../../../bin/go-check.js';
import { cliEntryPath, packageRoot } from '../package-root.js';
import { EngineInstallError, resolveEngineBinary } from './engine-binary.js';
import { CliUsageError } from './sentry.js';

/** A missing or mismatched engine reaches the user as a usage error: its message is the fix, a stack is not. */
function asUsageError<Located>(locate: () => Located): Located {
  try {
    return locate();
  } catch (error) {
    if (error instanceof EngineInstallError) throw new CliUsageError(error.message);
    throw error;
  }
}

function engineBinary(): string {
  return asUsageError(() => resolveEngineBinary({ packageRoot, environment: process.env, cwd: process.cwd() }));
}

/** How a command of this CLI starts the engine with `args`. */
function engineCommand(args: readonly string[]): GoCheck {
  const location = { environment: process.env, binDirectory: path.dirname(cliEntryPath), cwd: process.cwd() };
  return asUsageError(() => engineRun(args, location));
}

export { engineBinary, engineCommand };
