// What a per-item loop walks, in the terms the loop rules report: a small fixed set (the finding
// moves to review), a proven N+1 source such as database rows or request input (the finding is
// confirmed), or anything else (left as it was). Sentry's N+1 detector likewise needs a source
// query whose result feeds the loop; unknown domains keep their default so recall does not drop.
import { BOUNDED_COLLECTION_REASON, loopDomainProvenance } from './collection-provenance.js';
import type { Node } from 'typescript';
import type { CollectionProvenance } from './collection-provenance.js';
import type { PerformanceRuleContext, ReportDetails } from '../../shared/types.js';

type LoopDomain =
  { kind: 'bounded'; reason: string } | { kind: 'source'; provenance: CollectionProvenance } | { kind: 'other' };

const OTHER: LoopDomain = { kind: 'other' };

function loopDomain(node: Node, context: PerformanceRuleContext): LoopDomain {
  const provenance = loopDomainProvenance(node, context);
  if (provenance.size === 'bounded') return { kind: 'bounded', reason: BOUNDED_COLLECTION_REASON };
  if (provenance.size === 'large' && (provenance.source === 'database' || provenance.source === 'request'))
    return { kind: 'source', provenance };
  return OTHER;
}

function sourceConfidenceReason({ source, reason }: CollectionProvenance): string {
  return source === 'database'
    ? `The loop walks rows from a database query (${reason}), so the repeated work grows with stored data.`
    : `The loop walks request input (${reason}), so the caller controls how often the work repeats.`;
}

// Report details for a finding whose loop walks a proven source; undefined for every other domain.
function confirmedSourceDetails(domain: LoopDomain): ReportDetails | undefined {
  if (domain.kind !== 'source') return;
  return { confidence: 'confirmed', confidenceReason: sourceConfidenceReason(domain.provenance) };
}

function boundedDomainReason(domain: LoopDomain): string | undefined {
  return domain.kind === 'bounded' ? domain.reason : undefined;
}

export { boundedDomainReason, confirmedSourceDetails, loopDomain, sourceConfidenceReason };
export type { LoopDomain };
