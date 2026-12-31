// The security rule tables, from engine/internal/ruledata/rules/security.json. Edit that file. Plain data, so every
// command can validate --ignore against security ids without loading rule code.
import { readRuleData } from '../../rule-data.js';
import type { ImpactLevel } from '../../types.js';

interface RuleInfo {
  group: string;
  needs: string;
}

const data = readRuleData<{
  movedRuleInfo: Record<string, RuleInfo>;
  groups: Record<string, Record<string, { needs: string }>>;
  unfixedKnownRules: string[];
  polyglotRules: string[];
  impactByRule: Record<string, ImpactLevel>;
}>('rules/security.json');

const ruleInfo: Record<string, RuleInfo> = { ...data.movedRuleInfo };
for (const [group, rules] of Object.entries(data.groups)) {
  for (const [ruleId, info] of Object.entries(rules)) {
    if (Object.hasOwn(ruleInfo, ruleId)) throw new Error('Duplicate security rule id: ' + ruleId);
    ruleInfo[ruleId] = { group, ...info };
  }
}

const { impactByRule, polyglotRules, unfixedKnownRules } = data;
const securityRules = Object.keys(ruleInfo);
// Findings of these rules count for `--fail-on contract`. None yet; see the security design, open
// question 1.
const contractRules = new Set<string>();
export { securityRules, polyglotRules, unfixedKnownRules, ruleInfo, impactByRule, contractRules };
