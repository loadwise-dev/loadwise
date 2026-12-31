import { requestEngineScan } from '../../shared/system/engine-scan.js';
import type { Finding } from '../../shared/types.js';

interface PlanInspection {
  engine: 'postgresql' | 'mongodb';
  findings: Finding[];
}

// Measured database queries share an engine session.
export function inspectPlan(document: unknown): PlanInspection {
  const answer = requestEngineScan<PlanInspection>('evidence', 'plan', { operation: 'plan', document }, 'session');
  if ('error' in answer) throw new TypeError(answer.error);
  return answer.result;
}
