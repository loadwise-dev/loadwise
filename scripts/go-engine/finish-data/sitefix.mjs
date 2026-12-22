// The site-fix tables the Go finisher reads: every rule's why-comment as the real formatter writes it, the fix safety
// tiers, and the rule ids each JavaScript site-fix builder module registers, in registry order.
import { compareCodeUnits } from '../common.mjs';

export default async function sitefix({ importLib }) {
  const { builderModuleLoaders } = await importLib('performance/site-fix.js', ['builderModuleLoaders']);
  const { whyComment } = await importLib('shared/fix/fix-presentation.js');
  const { unsafeFixReasons } = await importLib('shared/fix/fix-safety-tiers.js');
  const { fixRationaleByRule } = await importLib('shared/fix/fix-rationales.js');
  const { rulesByPillar, pillarOrder } = await importLib('shared/rule-registry.js');

  const builderModules = [];
  const javaScriptRules = [];
  for (const [name, load] of builderModuleLoaders) {
    const rules = Object.keys((await load()).default);
    builderModules.push({ module: name, rules });
    for (const rule of rules) if (!javaScriptRules.includes(rule)) javaScriptRules.push(rule);
  }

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
