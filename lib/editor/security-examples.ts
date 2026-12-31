// The security fix examples, from engine/internal/ruledata/examples/security.json. Edit that file.
import { readRuleData } from '../shared/rule-data.js';
import type { FixExample } from './types/fix-example.js';

const { examples, polyglot } = readRuleData<{
  examples: Record<string, readonly string[]>;
  polyglot: Record<string, FixExample>;
}>('examples/security.json');

function exampleFor(ruleId: string, languageId: string): FixExample | undefined {
  if (Object.hasOwn(polyglot, ruleId) && languageId === polyglot[ruleId].language) return { ...polyglot[ruleId] };
  if (!Object.hasOwn(examples, ruleId)) return;
  if (!['javascript', 'javascriptreact', 'typescript', 'typescriptreact'].includes(languageId)) return;
  const [code, note] = examples[ruleId];
  return { language: languageId.startsWith('typescript') ? 'typescript' : 'javascript', code, note };
}

export { exampleFor };
