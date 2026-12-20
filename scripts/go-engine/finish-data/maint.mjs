// The maintainability site-fix tables: every rule with a JavaScript fix builder, in registry order, so the Go finisher
// knows which findings still need the JavaScript builders when a rule is not ported.
export default async function maint({ importLib }) {
  const siteFix = await importLib('maintainability/cli/site-fix.js');
  return {
    fixRuleIds: siteFix.maintainabilityFixRuleIds(),
  };
}
