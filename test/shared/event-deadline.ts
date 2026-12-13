// A deadline only bounds how long a test waits for an event, and a wait that succeeds returns as soon as the event
// fires, so a generous deadline costs nothing on a pass. Deadlines set close to observed times fail on a loaded
// runner instead: Windows CI runs two to three times slower than a developer machine. The runner's per-test timeout
// (scripts/test-timeout.ts) still stops a real hang.
const baseEventDeadlineMilliseconds = 120_000;
export const eventDeadlineScaleVariable = 'LOADWISE_TEST_DEADLINE_SCALE';

/** The longest a test waits for one event, scaled by `LOADWISE_TEST_DEADLINE_SCALE` on a slow machine. */
export function eventDeadlineMilliseconds(env: NodeJS.ProcessEnv = process.env): number {
  const configured = env[eventDeadlineScaleVariable];
  if (configured === undefined || configured === '') return baseEventDeadlineMilliseconds;
  const scale = Number(configured);
  if (!Number.isFinite(scale) || scale <= 0) {
    throw new Error(`${eventDeadlineScaleVariable} must be a positive number.`);
  }
  return Math.round(baseEventDeadlineMilliseconds * scale);
}
