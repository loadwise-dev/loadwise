// The site-fix tables the Go finisher reads: every rule's why-comment as the real formatter writes it, the fix safety
// tiers, and the rule ids each site-fix builder module registers, in registry order.
import { compareCodeUnits } from '../common.mjs';
import fixedTables from './fixed-tables.json' with { type: 'json' };

export default async function sitefix({ importLib }) {
  const { whyComment } = await importLib('shared/fix/fix-presentation.js');
  const { fixRationaleByRule } = await importLib('shared/fix/fix-rationales.js');
  const { rulesByPillar, pillarOrder } = await importLib('shared/rule-registry.js');

  const { builderModules, unsafeFixReasons } = fixedTables.sitefix;
  const javaScriptRules = [...new Set(builderModules.flatMap(({ rules }) => rules))];

  const everyRule = new Set([
    ...pillarOrder.flatMap((pillar) => Object.keys(rulesByPillar[pillar].impactByRule)),
    ...Object.keys(fixRationaleByRule),
    ...javaScriptRules,
  ]);
  const whyComments = {};
  for (const ruleId of [...everyRule].sort(compareCodeUnits)) {
    const comment = whyComment(ruleId);
    if (comment !== undefined) whyComments[ruleId] = comment;
  }
  return {
    builderModules,
    javaScriptRules,
    whyComments,
    unsafeFixReasons,
  };
}
