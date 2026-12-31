// Reads the rule data: engine/internal/ruledata holds the only hand-edited copy of the rule ids, impacts,
// descriptions, default visibility policy and fix examples. The Go engine embeds the same files.
import fs from 'node:fs';
import { packagePath } from './package-root.js';

/** The parsed data file, such as 'rules/security.json'. */
export function readRuleData<Data>(name: string): Data {
  return JSON.parse(fs.readFileSync(packagePath('engine/internal/ruledata', name), 'utf8'));
}
