import { needsFixReview } from '../fix/review-fix-mode.js';
import type { Finding } from '../types.js';

const automaticFixSignal = 'loadwise:automatic-fixes-available';
const collectFixSignals = 'LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS';
const findingCountSignal = 'loadwise:text-finding-count';

function isFindingCount(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0;
}

function reportTextFindings(findings: readonly Finding[]): void {
  if (!process.send || !process.connected || process.env[collectFixSignals] !== '1') return;
  process.send({ kind: findingCountSignal, count: findings.length }, undefined, undefined, () => undefined);
  if (findings.some(({ fix }) => fix?.changes.length && !needsFixReview(fix))) {
    process.send(automaticFixSignal, undefined, undefined, () => undefined);
  }
}

export { automaticFixSignal, collectFixSignals, findingCountSignal, isFindingCount, reportTextFindings };
