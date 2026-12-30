import type { Finding, ImpactLevel } from '../types.js';

const impactRank: Readonly<Record<ImpactLevel, number>> = { low: 1, medium: 2, high: 3, critical: 4 };
const unrankedImpact = 0;

function impactRankOf(finding: Finding): number {
  return finding.impactLevel ? impactRank[finding.impactLevel] : unrankedImpact;
}

// The GitHub views sort only by impact and keep the input order for ties. Once a rank
// fills its entire display limit, a later tie cannot be shown even if no higher ranks arrive.
function limitPerImpact(limit: number) {
  const retained = new Map<number, number>();
  return (rank: number): boolean => {
    const count = retained.get(rank) ?? 0;
    if (count >= limit) return false;
    retained.set(rank, count + 1);
    return true;
  };
}

export { impactRankOf, limitPerImpact, unrankedImpact };
