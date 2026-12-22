// What a process that stores scan reports needs from modules that must not load the scan cache: which repository a
// parent watches for it, and a way to read Loadwise's own state without counting it as a report input.
import { pathToFileURL } from 'node:url';
import { packagePath } from '../package-root.js';

const topLevelVariable = 'LOADWISE_INTERNAL_SCAN_CACHE_TOP_LEVEL';
const keyedFilesVariable = 'LOADWISE_INTERNAL_SCAN_CACHE_KEYED_FILES';
const outsideSourceSignal = 'loadwise:outside-repository-source';

/** What a cached run hands its child so the child can report sources read from outside the repository. */
interface SourceWatch {
  topLevel: string;
  /** Files outside the repository whose contents the cache key already holds, such as tsconfig bases. */
  keyedFiles: readonly string[];
  onOutsideSource(): void;
  onMessage?(message: unknown): void;
}

// True while Loadwise reads bookkeeping that the cache key already covers; see withoutSourceObservation.
let observationPaused = false;

/**
 * Runs synchronous reads of state the scan cache already keys, such as the review history behind remembered verdicts,
 * without counting them as report inputs: that history lives outside the repository and would otherwise stop every
 * report that applies verdicts from being stored.
 */
function withoutSourceObservation<Result>(run: () => Result): Result {
  const previous = observationPaused;
  observationPaused = true;
  try {
    return run();
  } finally {
    observationPaused = previous;
  }
}

const sourceObservationPaused = (): boolean => observationPaused;

/** The repository whose files a parent keys, when this process runs for a scan cache. */
const watchedRepository = (): string | undefined => process.env[topLevelVariable] || undefined;

function isOutsideSourceSignal(message: unknown): boolean {
  return message === outsideSourceSignal;
}

/** The node arguments and environment that make a checker child watch its reads for `watch`. */
function sourceWatchSpawn(watch: SourceWatch): { execArgv: string[]; env: Record<string, string> } {
  // Loaded by the child only, so a parent that does not watch loads none of it.
  const watcher = packagePath('dist', 'lib', 'shared', 'analysis', 'scan-cache-sources.js');
  return {
    execArgv: ['--import', pathToFileURL(watcher).href],
    env: { [topLevelVariable]: watch.topLevel, [keyedFilesVariable]: JSON.stringify(watch.keyedFiles) },
  };
}

export {
  isOutsideSourceSignal,
  keyedFilesVariable,
  outsideSourceSignal,
  sourceObservationPaused,
  sourceWatchSpawn,
  topLevelVariable,
  watchedRepository,
  withoutSourceObservation,
};
export type { SourceWatch };
