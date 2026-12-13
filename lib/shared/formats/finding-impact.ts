import type { Finding, ImpactLevel } from '../types.js';

const impactRank: Readonly<Record<ImpactLevel, number>> = { low: 1, medium: 2, high: 3, critical: 4 };
const unrankedImpact = 0;

function impactRankOf(finding: Finding): number {
  return finding.impactLevel ? impactRank[finding.impactLevel] : unrankedImpact;
}

export { impactRankOf, unrankedImpact };
