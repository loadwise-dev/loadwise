// The WCAG 2.2 success criteria each accessibility rule relates to. An empty list marks a rule that is best practice or
// whose criterion depends on context. Keep sorted by rule id; test/accessibility/wcag-criteria.test.ts checks coverage.
import { readRuleData } from '../../rule-data.js';

const { wcagCriteriaByRule } = readRuleData<{ wcagCriteriaByRule: Record<string, readonly string[]> }>(
  'rules/accessibility.json',
);

/** The criteria of an accessibility rule; empty for other checkers' rules and for best-practice rules. */
function wcagCriteriaOf(ruleId: string): readonly string[] {
  return Object.hasOwn(wcagCriteriaByRule, ruleId) ? wcagCriteriaByRule[ruleId] : [];
}

export { wcagCriteriaByRule, wcagCriteriaOf };
