// Node work that needs nothing from a scan can run while the Go engine scans programs in its own process, instead of
// after the engine has answered. The work is queued where its result would be computed, runs while the next program
// request waits for the engine, or where its result is taken if no request came first, and its output is held back and
// written where the result is taken. Stdout, stderr and once-per-run notes therefore come out as if it ran there.
import { holdingNotes, noteOnce } from '../../shared/reporting/coverage-notes.js';

type HeldOutput =
  | { stream: NodeJS.WriteStream; chunk: string | Uint8Array; encoding?: BufferEncoding }
  | { key: string; message: string };

type Settled<Result> =
  { failed: false; value: Result; held: HeldOutput[] } | { failed: true; error: unknown; held: HeldOutput[] };

interface Overlapped<Result> {
  /** The work's result, or its error, with its output written now. */
  take(): Result;
}

const queued = new Set<() => void>();

type WriteCallback = (error?: Error | null) => void;

function holdingOutput<Result>(held: HeldOutput[], work: () => Result): Result {
  const streams = [process.stdout, process.stderr];
  const writes = streams.map((stream) => stream.write);
  for (const stream of streams) {
    stream.write = (
      chunk: string | Uint8Array,
      encoding?: BufferEncoding | WriteCallback,
      callback?: WriteCallback,
    ): boolean => {
      const done = typeof encoding === 'function' ? encoding : callback;
      held.push({ stream, chunk, ...(typeof encoding === 'string' && { encoding }) });
      if (done) process.nextTick(done);
      return true;
    };
  }
  try {
    return holdingNotes((key, message) => held.push({ key, message }), work);
  } finally {
    streams.forEach((stream, index) => {
      stream.write = writes[index];
    });
  }
}

function replay(held: readonly HeldOutput[]): void {
  for (const output of held) {
    if ('key' in output) noteOnce(output.key, output.message);
    else if (output.encoding) output.stream.write(output.chunk, output.encoding);
    else output.stream.write(output.chunk);
  }
}

/** Queues `work` to run while the Go engine scans; under the JS engine it runs when its result is taken. */
function overlapWithEngine<Result>(work: () => Result): Overlapped<Result> {
  let settled: Settled<Result> | undefined;
  const run = () => {
    queued.delete(run);
    const held: HeldOutput[] = [];
    try {
      settled = { failed: false, value: holdingOutput(held, work), held };
    } catch (error) {
      settled = { failed: true, error, held };
    }
  };
  queued.add(run);
  return {
    take() {
      if (!settled) {
        queued.delete(run);
        return work();
      }
      const { held } = settled;
      replay(held);
      if (settled.failed) throw settled.error;
      return settled.value;
    },
  };
}

/** Runs the queued work; the caller has handed the engine a request and is about to wait for its answer. */
function runOverlappedWork(): void {
  for (const run of queued) run();
}

export { overlapWithEngine, runOverlappedWork };
export type { Overlapped };
