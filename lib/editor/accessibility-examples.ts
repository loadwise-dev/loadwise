// Generic fix examples for the accessibility rules. Markup differs between JSX (`onClick`, `tabIndex`) and HTML, Vue,
// Svelte and Angular templates, so a rule lists both spellings. The texts are in
// engine/internal/ruledata/examples/accessibility.json.
import { readRuleData } from '../shared/rule-data.js';
import type { FixExample } from './types/fix-example.js';

interface MarkupChange {
  before: string;
  code: string;
}

interface AccessibilityExample {
  jsx: MarkupChange;
  html: MarkupChange;
  note: string;
}

const examples = readRuleData<Record<string, AccessibilityExample>>('examples/accessibility.json');

const reactLanguages = ['javascriptreact', 'typescriptreact'];
const markupLanguages = ['html', 'vue', 'svelte', 'angular', 'angular-html'];

function exampleFor(ruleId: string, languageId: string): FixExample | undefined {
  if (!Object.hasOwn(examples, ruleId)) return;
  const { jsx, html, note } = examples[ruleId];
  if (reactLanguages.includes(languageId)) {
    return { language: languageId.startsWith('typescript') ? 'typescript' : 'javascript', ...jsx, note };
  }
  if (!markupLanguages.includes(languageId)) return;
  return { language: 'html', ...html, note };
}

export { exampleFor };
