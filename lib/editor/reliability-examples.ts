// Reliability examples fall back to performance-examples.ts for rules that moved between checkers.
import { readRuleData } from '../shared/rule-data.js';
import { exampleFor as performanceExample } from './performance-examples.js';
import type { FixExample } from './types/fix-example.js';

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const { examples, polyglot } = readRuleData<{
  examples: Record<string, { before: string; code: string; note: string }>;
  polyglot: Record<string, FixExample>;
}>('examples/reliability.json');

const scriptLanguages = ['javascript', 'javascriptreact', 'typescript', 'typescriptreact'];

function exampleFor(ruleId: string, languageId: string, message = ''): FixExample | undefined {
  if (Object.hasOwn(polyglot, ruleId)) {
    const example = polyglot[ruleId];
    return languageId === example.language ? { ...example } : undefined;
  }
  if (!Object.hasOwn(examples, ruleId)) return performanceExample(ruleId, languageId, message);
  if (!scriptLanguages.includes(languageId)) return;
  const { before, code, note } = examples[ruleId];
  return { language: languageId.startsWith('typescript') ? 'typescript' : 'javascript', before, code, note };
}

export { exampleFor };
