// What a process that stores scan reports needs from modules that must not load the scan cache: which repository a
// parent watches for it, and a way to read Loadwise's own state without counting it as a report input.
const topLevelVariable = 'LOADWISE_INTERNAL_SCAN_CACHE_TOP_LEVEL';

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

export { sourceObservationPaused, topLevelVariable, watchedRepository, withoutSourceObservation };
