// Default per-test timeout for the test runner, so a hung test fails by name instead of running until the CI job's
// 30-minute limit kills the whole shard. The slowest suite (editor/language-server) sums to about 250 seconds of
// top-level test time on Ubuntu, and Windows runners take two to three times as long. 15 minutes leaves headroom over
// that for any single test or file while still failing well before the job limit.
export const defaultTestTimeoutMilliseconds = 15 * 60 * 1000;
// Node schedules larger timer delays at one millisecond.
const maximumTimerMilliseconds = 2_147_483_647;
export const testTimeoutVariable = 'LOADWISE_TEST_TIMEOUT_MS';

/** Adds `--test-timeout` unless the caller passed it, using `LOADWISE_TEST_TIMEOUT_MS` when that is set. */
export function withDefaultTestTimeout(options: readonly string[], env: NodeJS.ProcessEnv): string[] {
  if (options.some((option) => option === '--test-timeout' || option.startsWith('--test-timeout='))) {
    return [...options];
  }
  const milliseconds = env[testTimeoutVariable] || String(defaultTestTimeoutMilliseconds);
  if (!/^[1-9]\d*$/.test(milliseconds)) {
    throw new Error(`${testTimeoutVariable} must be a whole number of milliseconds.`);
  }
  if (Number(milliseconds) > maximumTimerMilliseconds) {
    throw new Error(`${testTimeoutVariable} cannot exceed ${maximumTimerMilliseconds} milliseconds.`);
  }
  return [`--test-timeout=${milliseconds}`, ...options];
}
