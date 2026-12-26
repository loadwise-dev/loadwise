import { parseArgs } from 'node:util';
import { pillarOfRule, pillarOrder, rulesByPillar, subcommandScanRules } from './rule-registry.js';
import { canDismiss } from './system/can-dismiss.js';
import { ruleDocUrl } from './reporting/rule-docs.js';
import { didYouMean } from './system/nearest-match.js';
import { wcagCriteriaOf } from './rules/accessibility/wcag-criteria.js';
import type { FixExample } from '../editor/types/fix-example.js';
import type { PillarName } from './types/pillar-name.js';
import { exampleFor } from '../editor/performance-examples.js';
import { exampleFor as exampleForReliabilityExamples } from '../editor/reliability-examples.js';
import { exampleFor as exampleForMaintainabilityExamples } from '../editor/maintainability-examples.js';
import { exampleFor as exampleForSecurityExamples } from '../editor/security-examples.js';
import { exampleFor as exampleForAccessibilityExamples } from '../editor/accessibility-examples.js';

interface ExplainedPillar {
  name: string;
  checker: string;
  exampleFor(ruleId: string, language: string, message: string): FixExample | undefined;
}

const explainedPillars: Record<PillarName, ExplainedPillar> = {
  performance: { name: 'Performance', checker: 'perf', exampleFor },
  reliability: { name: 'Reliability', checker: 'rel', exampleFor: exampleForReliabilityExamples },
  maintainability: { name: 'Maintainability', checker: 'maint', exampleFor: exampleForMaintainabilityExamples },
  security: { name: 'Security', checker: 'sec', exampleFor: exampleForSecurityExamples },
  accessibility: { name: 'Accessibility', checker: 'a11y', exampleFor: exampleForAccessibilityExamples },
};

function explainRule(ruleId: string): string {
  const pillar = pillarOfRule(ruleId);
  if (!pillar) {
    const allRuleIds = pillarOrder.flatMap((candidate) => Object.keys(rulesByPillar[candidate].impactByRule));
    throw new Error(
      `Unknown rule "${ruleId}".${didYouMean(ruleId, allRuleIds)} Use the rule name shown before the #finding-id, or run loadwise explain --list --search <keyword>.`,
    );
  }
  const { name, exampleFor: pillarExample } = explainedPillars[pillar];
  const { impactByRule, descriptionByRule } = rulesByPillar[pillar];
  const language =
    pillar === 'accessibility' ? 'html' : (/^(python|csharp|java|go|rust|php|ruby)-/.exec(ruleId)?.[1] ?? 'typescript');
  const example = pillarExample(ruleId, language, '');
  const lines: string[] = [`${ruleId} (${name}, default impact ${impactByRule[ruleId]})`, descriptionByRule[ruleId]];
  const wcagCriteria = pillar === 'accessibility' ? wcagCriteriaOf(ruleId) : [];
  if (wcagCriteria.length) lines.push(`WCAG 2.2: ${wcagCriteria.join(', ')}`);
  const documentation = ruleDocUrl(ruleId);
  if (documentation) lines.push(`Documentation: ${documentation}`);
  if (example) lines.push('', 'Example change', example.code);
  if (example?.note) lines.push('', example.note);
  if (rulesByPillar[pillar].knownRules.has(ruleId) && !subcommandScanRules.has(ruleId)) {
    if (canDismiss(ruleId) && (language === 'typescript' || language === 'html')) {
      lines.push(
        '',
        `To accept one JS, TS, JSX or TSX finding, add "// loadwise-reviewed ${ruleId} -- <reason>" on the line above.`,
        `Between JSX children, write "{/* loadwise-reviewed ${ruleId} -- <reason> */}" instead.`,
      );
    }
    lines.push(`To turn this rule off, set "rules": {"${ruleId}": "off"} in loadwise.config.json.`);
  }
  return lines.join('\n');
}

const usage = `Usage: loadwise explain <rule-id>
       loadwise explain --list [--checker <checker>] [--search <text>]`;

function listRules(checker?: string, search?: string): string {
  const selected =
    checker !== undefined
      ? pillarOrder.filter((pillar) => pillar === checker || explainedPillars[pillar].checker === checker)
      : pillarOrder;
  if (!selected.length) throw new Error(`Invalid checker "${checker}". Use perf, rel, maint, sec, or a11y.`);
  const query = search?.trim().toLowerCase() ?? '';
  const matches = selected.flatMap((pillar) => {
    const { name } = explainedPillars[pillar];
    const { impactByRule, descriptionByRule } = rulesByPillar[pillar];
    return Object.keys(impactByRule)
      .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
      .filter((rule) => `${rule} ${descriptionByRule[rule] ?? ''}`.toLowerCase().includes(query))
      .map((rule) => `${rule} (${name}, default impact ${impactByRule[rule]})`);
  });
  return matches.length ? matches.join('\n') : 'No matching rules.';
}

function runExplain(args: readonly string[]) {
  const { values, positionals } = parseArgs({
    args: [...args],
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      list: { type: 'boolean' },
      checker: { type: 'string' },
      search: { type: 'string' },
    },
  });
  if (values.help) {
    console.log(usage);
  } else if (values.list && !positionals.length) {
    console.log(listRules(values.checker, values.search));
  } else if (!values.list && values.checker === undefined && values.search === undefined && positionals.length === 1) {
    console.log(explainRule(positionals[0]));
  } else {
    throw new Error(usage);
  }
  return 0;
}

export { explainRule, runExplain };
