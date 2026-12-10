// `--rules`: score a few rules quickly by scanning only the repositories that hold their labels,
// with only the checkers those rules belong to.

interface RuleLabel {
  pillar: string;
  ruleId: string;
}

export interface RuleTargets {
  /** `pillar/rule` keys, as the scorer reports them. */
  ruleKeys: Set<string>;
  repos: Set<string>;
  pillars: Set<string>;
}

// Each requested rule is `rule` (any checker) or `pillar/rule`. A rule without labels has no
// repository to scan and nothing to score, so it is an error rather than an empty result.
export function selectRuleTargets(requested: string, labelsByRepo: Record<string, readonly RuleLabel[]>): RuleTargets {
  const wanted = requested
    .split(',')
    .map((rule) => rule.trim())
    .filter(Boolean);
  if (!wanted.length) throw new Error('--rules needs at least one rule id.');
  const targets: RuleTargets = { ruleKeys: new Set(), repos: new Set(), pillars: new Set() };
  const unlabelled: string[] = [];
  for (const rule of wanted) {
    const matches = ([pillar, ruleId]: readonly [string, string]) => rule === ruleId || rule === `${pillar}/${ruleId}`;
    let found = false;
    for (const [repo, labels] of Object.entries(labelsByRepo)) {
      for (const label of labels) {
        if (!matches([label.pillar, label.ruleId])) continue;
        found = true;
        targets.ruleKeys.add(`${label.pillar}/${label.ruleId}`);
        targets.repos.add(repo);
        targets.pillars.add(label.pillar);
      }
    }
    if (!found) unlabelled.push(rule);
  }
  if (unlabelled.length) throw new Error(`No corpus labels for: ${unlabelled.join(', ')}.`);
  return targets;
}

export function pickRules<Stats>(rules: Record<string, Stats>, ruleKeys: ReadonlySet<string>): Record<string, Stats> {
  return Object.fromEntries(Object.entries(rules).filter(([key]) => ruleKeys.has(key)));
}
