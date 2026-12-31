// Rules whose findings come from SQL files, plans or traces rather than a TypeScript source line, plus the newest
// source rules. Each entry is a before/after pair that does not depend on the editor language. The texts are in
// engine/internal/ruledata/examples/performance.json.
import { readRuleData } from '../shared/rule-data.js';
import type { FixExample } from './types/fix-example.js';

const { standalone: standaloneExamples } = readRuleData<{ standalone: Record<string, FixExample> }>(
  'examples/performance.json',
);

export { standaloneExamples };
