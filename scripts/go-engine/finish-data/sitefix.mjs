// The site-fix tables the Go finisher reads: every rule's why-comment, the fix safety tiers, and the rule ids each
// site-fix builder module registers, in registry order.
import fixedTables from './fixed-tables.json' with { type: 'json' };

export default function sitefix() {
  const { builderModules, unsafeFixReasons, whyComments } = fixedTables.sitefix;
  const javaScriptRules = [...new Set(builderModules.flatMap(({ rules }) => rules))];
  return { builderModules, javaScriptRules, whyComments, unsafeFixReasons };
}
