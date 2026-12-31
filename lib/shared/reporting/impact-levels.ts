// How much a finding matters, shared by every pillar so one `--min-impact` flag means the same everywhere.
//
// Each pillar keeps its own table in its rule-ids.cjs: `impactByRule`, a plain object from rule id to one of
// `impactLevels`. The finding field is `impactLevel`; `impact` is already the before/after estimate.

import type { ImpactLevel } from '../types.js';

const impactLevels: readonly ImpactLevel[] = ['low', 'medium', 'high', 'critical'];

function isImpactLevel(value: unknown): value is ImpactLevel {
  return impactLevels.some((level) => level === value);
}

// Returns the validated level, or undefined when the flag was not given.
function parseMinImpact(value: unknown): ImpactLevel | undefined {
  if (value === undefined) return undefined;
  if (!isImpactLevel(value)) throw new Error(`--min-impact must be one of ${impactLevels.join(', ')}.`);
  return value;
}

export { impactLevels, parseMinImpact };
