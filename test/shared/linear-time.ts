import assert from 'node:assert/strict';
import { setFlagsFromString } from 'node:v8';
import { runInNewContext } from 'node:vm';

/** The full-size input is this many times the small one: linear work grows about 4×, quadratic work about 16×. */
const sizeRatio = 4;
/** Growth at or above this fails. It sits between the linear and the quadratic expectation. */
const maxGrowth = 8;
/**
 * Each measurement repeats the scan for its small input to run about this long. On busy CI runners one GC pause or
 * descheduled moment made a single 30 ms run of linear code grow 11×; here such a pause is a small part of the total.
 */
const minimumSmallMilliseconds = 100;
/** Repetitions stop here, so a scan too fast for the timer to measure still finishes quickly. */
const maximumRepetitions = 1000;
/**
 * A full-size run faster than this is not judged. Quadratic work on these inputs of tens of thousands of elements
 * takes far longer, and at this speed the memory caches decide the growth instead: on a CI runner the 400 KB
 * netlify.toml input ran 8.2× as long as its 100 KB quarter (37 µs to 302 µs) in every round.
 */
const fastEnoughMilliseconds = 1;
/** Each round takes this many measurements of both sizes and keeps the fastest total of each. */
const measurementsPerRound = 3;
/** A round over the bound is measured again, up to this many rounds. Quadratic work fails every round; noise rarely does. */
const rounds = 3;

/**
 * Node defines `gc` only with --expose-gc. The flag can also be set while running, and a context created afterwards
 * sees the function, as Jest does to detect leaks; the flag is cleared again so later contexts are unaffected.
 */
function garbageCollector(): () => void {
  if (globalThis.gc) return globalThis.gc;
  setFlagsFromString('--expose-gc');
  const collect: unknown = runInNewContext('gc');
  setFlagsFromString('--no-expose-gc');
  if (typeof collect !== 'function') throw new Error('V8 did not expose gc to a new context.');
  return () => collect();
}

const collectGarbage = garbageCollector();

function elapsedMilliseconds(scan: () => void): number {
  const started = performance.now();
  scan();
  return performance.now() - started;
}

/**
 * Times `repetitions` runs of each size, alternating one small and one full run, so a busy spell on the runner slows
 * both totals alike. Repeating the scan, instead of growing the input, keeps the input sizes the test chose: a larger
 * input can cross a stack or memory limit and measure that instead of the scanner's growth.
 */
function interleavedTimes(small: () => void, full: () => void, repetitions: number) {
  // Garbage from earlier measurements and other tests is collected here, outside the timed spans.
  collectGarbage();
  let smallMilliseconds = 0;
  let fullMilliseconds = 0;
  for (let repetition = 0; repetition < repetitions; repetition++) {
    smallMilliseconds += elapsedMilliseconds(small);
    fullMilliseconds += elapsedMilliseconds(full);
  }
  return { smallMilliseconds, fullMilliseconds };
}

function fastestTimes(small: () => void, full: () => void, repetitions: number) {
  let smallMilliseconds = Infinity;
  let fullMilliseconds = Infinity;
  for (let measurement = 0; measurement < measurementsPerRound; measurement++) {
    const times = interleavedTimes(small, full, repetitions);
    smallMilliseconds = Math.min(smallMilliseconds, times.smallMilliseconds);
    fullMilliseconds = Math.min(fullMilliseconds, times.fullMilliseconds);
  }
  return { smallMilliseconds, fullMilliseconds };
}

/**
 * Asserts that `scan(scale)` takes time proportional to its input, where `scale` is 1 for the full input and 1/4 for
 * the small one.
 *
 * Comparing the two sizes, instead of one run against a fixed budget, keeps the test stable on slow or busy CI
 * runners, which slow both runs down together, while a quadratic scan still grows about 16× and fails.
 */
export function assertLinearTime(scan: (scale: number) => void, label = 'scan'): void {
  const small = () => scan(1 / sizeRatio);
  const full = () => scan(1);
  // V8 coverage counters change how the scanners run: in the coverage workflow a 4× hosting-file input took 8.8× as
  // long in every round, though the same inputs grow about 4× locally with and without coverage. The coverage run
  // still executes both sizes; the growth is judged in the regular test jobs, which run these suites uninstrumented.
  if (process.env.NODE_V8_COVERAGE) {
    small();
    full();
    return;
  }
  let repetitions = 1;
  let times = { smallMilliseconds: 0, fullMilliseconds: 0 };
  let round = 0;
  while (round < rounds) {
    times = fastestTimes(small, full, repetitions);
    // A measurement whose small total is well short of the target is repeated with proportionally more runs, without
    // counting as a round. The count comes from measured runs, not from the first, slower ones before the JIT has
    // optimized the scanner, which would leave every measurement short and as exposed to a pause as one run.
    if (times.smallMilliseconds < minimumSmallMilliseconds / 2 && repetitions < maximumRepetitions) {
      repetitions = Math.min(
        maximumRepetitions,
        Math.ceil((repetitions * minimumSmallMilliseconds) / times.smallMilliseconds),
      );
      continue;
    }
    if (times.fullMilliseconds < times.smallMilliseconds * maxGrowth) return;
    if (times.fullMilliseconds / repetitions < fastEnoughMilliseconds) return;
    round++;
  }
  const { smallMilliseconds, fullMilliseconds } = times;
  assert.fail(
    `${label}: ${sizeRatio}× the input took ${(fullMilliseconds / smallMilliseconds).toFixed(1)}× as long ` +
      `(${smallMilliseconds.toFixed(1)} ms to ${fullMilliseconds.toFixed(1)} ms over ${repetitions} runs) in each of ` +
      `${rounds} rounds; linear work grows about ${sizeRatio}×`,
  );
}
