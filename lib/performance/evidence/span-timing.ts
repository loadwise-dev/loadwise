import type { LoopImpact } from '../../shared/types.js';

/** One OTLP span; the timestamps arrive as strings or numbers, and either may be missing. */
interface TimedSpan {
  startTimeUnixNano?: unknown;
  endTimeUnixNano?: unknown;
}

type Interval = [start: bigint, end: bigint];

const NANOSECONDS_PER_MILLISECOND = 1e6;
const MAX_OTLP_TIMESTAMP = (1n << 64n) - 1n;

function nanoseconds(value: unknown): bigint | undefined {
  if (typeof value === 'string') {
    if (!/^\d{1,20}$/.test(value)) return;
  } else if (typeof value !== 'number' || !Number.isInteger(value)) return;
  const timestamp = BigInt(value);
  return timestamp >= 0n && timestamp <= MAX_OTLP_TIMESTAMP ? timestamp : undefined;
}

// Collects the start/end times of one group of spans. A single missing or invalid timestamp
// voids the whole group, because a partial union would understate the cost.
class SpanTiming {
  intervals: Interval[] | null = [];
  valid = true;

  add(span: TimedSpan): void {
    if (!this.valid || !this.intervals) return;
    const start = nanoseconds(span.startTimeUnixNano);
    const end = nanoseconds(span.endTimeUnixNano);
    if (start === undefined || end === undefined || end < start) {
      this.valid = false;
      this.intervals = null;
      return;
    }
    this.intervals.push([start, end]);
  }

  impact(): LoopImpact | undefined {
    if (!this.valid || !this.intervals?.length) return;
    const sorted = this.intervals.slice().sort((left, right) => Number(left[0] - right[0]));
    let union = 0n;
    let slowest = 0n;
    let [currentStart, currentEnd] = sorted[0];
    for (const [start, end] of sorted) {
      if (end - start > slowest) slowest = end - start;
      if (start > currentEnd) {
        union += currentEnd - currentStart;
        currentStart = start;
        currentEnd = end;
      } else if (end > currentEnd) {
        currentEnd = end;
      }
    }
    union += currentEnd - currentStart;
    return {
      kind: 'estimated',
      measured: ['before'],
      before: Number(union) / NANOSECONDS_PER_MILLISECOND,
      after: Number(slowest) / NANOSECONDS_PER_MILLISECOND,
      unit: 'ms',
      method: 'OTLP start/end times; after assumes one batched operation costs as much as the slowest span',
    };
  }
}

export { SpanTiming };
