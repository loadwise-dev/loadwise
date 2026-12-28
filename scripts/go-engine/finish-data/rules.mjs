// The rule registry as the finisher reads it: each pillar's tables, the configurable ids in their Set order, and the
// default visibility policy evaluated for every id by the real functions.
import { compareCodeUnits } from '../common.mjs';

export default async function rules({ importLib }) {
  const { rulesByPillar, pillarOrder, pillarOfRule, subcommandScanRules } = await importLib('shared/rule-registry.js');
  const { configuredRuleIds } = await importLib('shared/reporting/pillar-rules.js');
  const visibility = await importLib('shared/review-first-rules.js', [
    'strictPillars',
    'secretRules',
    'dependencyRule',
  ]);
  const { ruleDocUrl } = await importLib('shared/reporting/rule-docs.js');
  const { skippedRulesNote } = await importLib('shared/reporting/skipped-rules.js');
  const { impactLevels } = await importLib('shared/reporting/impact-levels.js');

  const pillars = {};
  for (const pillar of pillarOrder) {
    const tables = rulesByPillar[pillar];
    pillars[pillar] = {
      knownRules: tables.knownRules,
      impactByRule: tables.impactByRule,
      descriptionByRule: tables.descriptionByRule,
      contractRules: tables.contractRules,
    };
  }
  const configured = [...configuredRuleIds()];
  const everyRule = [
    ...new Set([...configured, ...pillarOrder.flatMap((pillar) => Object.keys(rulesByPillar[pillar].impactByRule))]),
  ];
  const byRule = {};
  for (const ruleId of everyRule.sort(compareCodeUnits)) {
    byRule[ruleId] = {
      pillar: pillarOfRule(ruleId) ?? null,
      hiddenByDefault: visibility.isRuleHiddenByDefault(ruleId),
      docUrl: ruleDocUrl(ruleId) ?? null,
    };
  }
  return {
    pillarOrder,
    pillars,
    configuredRuleIds: configured,
    subcommandScanRules,
    byRule,
    defaultAdmittedRules: visibility.defaultAdmittedRules,
    reviewFirstRules: visibility.reviewFirstRules,
    strictPillars: visibility.strictPillars,
    secretRules: visibility.secretRules,
    dependencyRule: visibility.dependencyRule,
    reviewFirstReason: visibility.reviewFirstReason,
    unprovenRuleReason: visibility.unprovenRuleReason,
    providerTokenEvidence: visibility.providerTokenEvidence,
    completePrivateKeyEvidence: visibility.completePrivateKeyEvidence,
    skippedRulesNote,
    impactLevels,
  };
}
