// The checkers `loadwise check` can run, in report order. pillar-runners.ts runs them.
import { checkerDetails, pillarNames } from './checker-names.js';
import { rulesByPillar } from '../rule-registry.js';
import { CliUsageError } from '../system/sentry.js';
import type { PillarDefinition } from '../types/checker-run.js';

// findingRoot is the folder the checker's finding paths are relative to.
const pillars: PillarDefinition[] = [
  {
    ...checkerDetails('perf'),
    ruleIds: () => rulesByPillar.performance.knownRules,
    findingRoot: () => process.cwd(),
  },
  {
    ...checkerDetails('rel'),
    ruleIds: () => rulesByPillar.reliability.knownRules,
    findingRoot: () => process.cwd(),
  },
  {
    ...checkerDetails('maint'),
    ruleIds: () => rulesByPillar.maintainability.knownRules,
    findingRoot: (directory: string) => directory,
  },
  {
    ...checkerDetails('sec'),
    ruleIds: () => rulesByPillar.security.knownRules,
    findingRoot: () => process.cwd(),
  },
  {
    ...checkerDetails('a11y'),
    ruleIds: () => rulesByPillar.accessibility.knownRules,
    findingRoot: () => process.cwd(),
  },
];

function namesIn(list: string, flag: string): Set<string> {
  const names = new Set<string>();
  for (const selector of list
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)) {
    const checker = pillars.find(({ name, jsonKey }) => selector === name || selector === jsonKey);
    if (!checker) {
      const quotedSelector = JSON.stringify(selector).replaceAll(/[\u0085\u2028\u2029]/g, ' ');
      throw new Error(`Unknown ${flag} name ${quotedSelector}; use ${pillarNames.join(', ')}.`);
    }
    names.add(checker.name);
  }
  return names;
}

// Resolves --only and --skip to the registered pillars to run, in report order.
function selectPillars({ only, skip }: { only?: string; skip?: string }): PillarDefinition[] {
  if (only !== undefined && skip !== undefined) throw new Error('Choose either --only or --skip.');
  if (only !== undefined) {
    const chosen = namesIn(only, '--only');
    if (!chosen.size) throw new CliUsageError('--only needs at least one name.');
    return pillars.filter(({ name }) => chosen.has(name));
  }
  const skipped = skip === undefined ? new Set<string>() : namesIn(skip, '--skip');
  const selected = pillars.filter(({ name }) => !skipped.has(name));
  if (!selected.length) throw new CliUsageError('--skip leaves nothing to check.');
  return selected;
}

export { registeredRuleIds } from './pillar-rules.js';

export { pillars, selectPillars };
