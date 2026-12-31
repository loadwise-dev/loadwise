// The performance rule tables, from engine/internal/ruledata/rules/performance.json. Edit that file.
import { readRuleData } from '../../rule-data.js';
import type { ImpactLevel } from '../../types.js';

const data = readRuleData<{
  sourceRules: string[];
  indexRules: string[];
  databaseRules: string[];
  polyglotRules: string[];
  impactByRule: Record<string, ImpactLevel>;
  descriptionByRule: Record<string, string>;
}>('rules/performance.json');

const { sourceRules, indexRules, databaseRules, polyglotRules, impactByRule, descriptionByRule } = data;
const knownRules = new Set([...sourceRules, ...indexRules, ...databaseRules]);

export { sourceRules, indexRules, databaseRules, polyglotRules, knownRules, impactByRule, descriptionByRule };
