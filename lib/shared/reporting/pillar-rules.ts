import { pillarOrder, rulesByPillar } from '../rule-registry.js';
import { polyglotRules as performancePolyglotRules } from '../rules/performance/rule-ids.js';
import { polyglotRules as reliabilityPolyglotRules } from '../rules/reliability/rule-ids.js';
import { polyglotRules as securityPolyglotRules } from '../rules/security/rule-ids.js';

export { pillarNames } from './checker-names.js';

function registeredRuleIds(): Set<string> {
  return new Set(pillarOrder.flatMap((pillar) => [...rulesByPillar[pillar].knownRules]));
}

// Standalone polyglot commands read the project policy even though their rule IDs are not source flags.
function configuredRuleIds(): Set<string> {
  return new Set([
    ...registeredRuleIds(),
    ...performancePolyglotRules,
    ...reliabilityPolyglotRules,
    ...securityPolyglotRules,
  ]);
}

export { configuredRuleIds, registeredRuleIds };
