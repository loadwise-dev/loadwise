import { requestEngineScan } from '../../shared/system/engine-scan.js';
import type { Finding } from '../../shared/types.js';

interface TraceInspection {
  scannedSpans: number;
  eligibleDbSpans: number;
  findings: Finding[];
}

const DEFAULT_THRESHOLD = 5;

export function inspectTraces(
  document: unknown,
  { threshold = DEFAULT_THRESHOLD }: { threshold?: number } = {},
): TraceInspection {
  if (!Number.isSafeInteger(threshold) || threshold < 2)
    throw new RangeError('Trace threshold must be an integer of at least 2.');
  const answer = requestEngineScan<TraceInspection>(
    'evidence',
    'traces',
    { operation: 'traces', document, threshold },
    'session',
  );
  if ('error' in answer) throw new TypeError(answer.error);
  return answer.result;
}
