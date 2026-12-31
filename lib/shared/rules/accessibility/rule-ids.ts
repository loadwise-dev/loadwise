// The accessibility rule tables, from engine/internal/ruledata/rules/accessibility.json. Edit that file.
import { readRuleData } from '../../rule-data.js';
import type { ImpactLevel } from '../../types.js';

const data = readRuleData<{
  knownRules: string[];
  impactByRule: Record<string, ImpactLevel>;
  descriptionByRule: Record<string, string>;
}>('rules/accessibility.json');

const { impactByRule, descriptionByRule } = data;
const knownRules: ReadonlySet<string> = new Set(data.knownRules);

export { knownRules, impactByRule, descriptionByRule };
