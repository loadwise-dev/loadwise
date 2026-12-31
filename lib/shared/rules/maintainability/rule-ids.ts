// The maintainability rule tables, from engine/internal/ruledata/rules/maintainability.json. Edit that file.
import { readRuleData } from '../../rule-data.js';
import type { ImpactLevel } from '../../types.js';

const data = readRuleData<{
  knownRules: string[];
  failOnContractRules: string[];
  crossFileRules: string[];
  partiallyCheckedRules: string[];
  impactByRule: Record<string, ImpactLevel>;
  descriptionByRule: Record<string, string>;
}>('rules/maintainability.json');

const { crossFileRules, partiallyCheckedRules, impactByRule, descriptionByRule } = data;
const knownRules = new Set<string>(data.knownRules);
const failOnContractRules: ReadonlySet<string> = new Set(data.failOnContractRules);

export { knownRules, failOnContractRules, impactByRule, descriptionByRule, crossFileRules, partiallyCheckedRules };
