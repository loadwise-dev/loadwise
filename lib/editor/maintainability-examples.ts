// The maintainability fix examples, from engine/internal/ruledata/examples/maintainability.json. Edit that file.
import { readRuleData } from '../shared/rule-data.js';
import type { FixExample } from './types/fix-example.js';

interface Text {
  code: string;
  note: string;
}

const { editor, filePlacement } = readRuleData<{
  editor: Record<string, { note: string; code: Record<string, string> }>;
  filePlacement: { policy: Text; fallback: Text };
}>('examples/maintainability.json');

function placementExample(message: string): FixExample {
  const policy = /^The project places files ending in ([\w.-]+) under ([\w./-]+)\.(?:\n|$)/.exec(message ?? '');
  if (!policy) return { language: 'plaintext', ...filePlacement.fallback };
  const code = filePlacement.policy.code
    .replace('{{directory}}', () => policy[2])
    .replace('{{suffix}}', () => policy[1]);
  return { language: 'plaintext', code, note: filePlacement.policy.note };
}

function exampleFor(ruleId: string, languageId: string, message: string): FixExample | undefined {
  if (ruleId === 'file-placement') return placementExample(message);
  if (!Object.hasOwn(editor, ruleId)) return;
  const language =
    languageId === 'javascriptreact' ? 'javascript' : languageId === 'typescriptreact' ? 'typescript' : languageId;
  // Only the guard example exists for other languages; a script language reads JavaScript's for it.
  const lookup = ruleId === 'deep-control-flow' && language === 'typescript' ? 'javascript' : language;
  const { code, note } = editor[ruleId];
  if (Object.hasOwn(code, lookup)) return { language, code: code[lookup], note };
}

export { exampleFor };
