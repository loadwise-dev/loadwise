// Started by the Go check under --online, beside its scan: looks up one folder's lockfile and prints the dependency
// report as JSON, which the engine merges into the security report. Loads no scan code and no `typescript`.
import { describeCrash, isExpectedCliError } from '../../shared/system/sentry.js';
import { scanDependencies } from './scan.js';

// The engine holds this pipe open. When it ends, the engine is gone (finished, cancelled or killed), so nobody waits
// for the answer. Unreferenced: the pipe alone must not keep a finished lookup alive.
const stop = () => process.exit();
process.stdin.on('end', stop).on('error', stop).resume();
process.stdin.unref?.();

async function answer(directory: string) {
  try {
    return { report: await scanDependencies(directory) };
  } catch (error) {
    return { error: describeCrash(error), expected: isExpectedCliError(error) };
  }
}

process.stdout.write(JSON.stringify(await answer(process.argv[2])));
