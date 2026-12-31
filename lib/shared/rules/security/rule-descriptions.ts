// The security rule descriptions, from engine/internal/ruledata/rules/security.json. Edit that file.
import { readRuleData } from '../../rule-data.js';

const { descriptionByRule } = readRuleData<{ descriptionByRule: Record<string, string> }>('rules/security.json');

export { descriptionByRule };
