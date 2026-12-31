// The reliability rule tables, from engine/internal/ruledata/rules/reliability.json. Edit that file.
import { readRuleData } from '../../rule-data.js';
import type { ImpactLevel } from '../../types.js';

const data = readRuleData<{
  sourceRules: string[];
  migrationRules: string[];
  contractRules: string[];
  polyglotRules: string[];
  failOnContractRules: string[];
  impactByRule: Record<string, ImpactLevel>;
  descriptionByRule: Record<string, string>;
}>('rules/reliability.json');

const { sourceRules, migrationRules, contractRules, polyglotRules, impactByRule, descriptionByRule } = data;
const failOnContractRules: ReadonlySet<string> = new Set(data.failOnContractRules);
const knownRules = new Set([...sourceRules, ...migrationRules, ...contractRules, ...polyglotRules]);

export { sourceRules, migrationRules, contractRules, polyglotRules, failOnContractRules };
export { knownRules, impactByRule, descriptionByRule };
