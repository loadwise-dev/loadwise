import type { LoopImpact } from '../types.js';

const millisecondsPerSecond = 1000;

/**
 * An impact as printed: loop findings carry estimates, database findings can carry measurements.
 */
interface PrintableImpact extends Omit<LoopImpact, 'kind'> {
  kind: 'estimated' | 'measured';
}

type ImpactSide = 'before' | 'after';

function formatNumber(value: number): string {
  return value.toLocaleString('en-US', { maximumFractionDigits: Math.abs(value) < 10 ? 1 : 0 });
}

function formatAmount(value: string | number, unit: string): string {
  if (typeof value !== 'number') return `${value} ${unit}`;
  if (unit === 'ms' && value >= millisecondsPerSecond) return formatNumber(value / millisecondsPerSecond) + ' s';
  const singular = value === 1 && unit.endsWith('s') && unit !== 'ms' ? unit.slice(0, -1) : unit;
  return `${formatNumber(value)} ${singular}`;
}

function formatSide(impact: PrintableImpact, side: ImpactSide): string {
  const measured = impact.kind === 'measured' || impact.measured?.includes(side);
  const value = impact[side];
  const approximate = !measured && typeof value === 'number' ? '~' : '';
  return `${approximate}${formatAmount(value, impact.unit)} ${measured ? 'measured' : 'estimated'}`;
}

// Returns undefined for a millisecond impact with nothing measured behind it, which must never be
// printed.
function formatImpact(impact: PrintableImpact | undefined): string | undefined {
  if (!impact) return;
  if (impact.unit === 'ms' && impact.kind !== 'measured' && !impact.measured?.length) return;
  const method = String(impact.method).replace(/\.$/, '');
  let before = formatSide(impact, 'before');
  let after = formatSide(impact, 'after');
  if (
    before === after &&
    impact.kind === 'measured' &&
    impact.unit === 'ms' &&
    typeof impact.before === 'number' &&
    typeof impact.after === 'number' &&
    impact.before !== impact.after
  ) {
    before = `${impact.before} ms measured`;
    after = `${impact.after} ms measured`;
  }
  return `Impact: ${before} -> ${after}; method: ${method}.`;
}

export { formatImpact };
