// What the rule registry needs beyond the rule data (engine/internal/ruledata, which the Go engine reads itself): the
// order of the pillars and the impact levels, which TypeScript also uses, and the note about rules a scan skipped.
import fixedTables from './fixed-tables.json' with { type: 'json' };

export default async function rules({ importLib }) {
  const { pillarOrder } = await importLib('shared/rule-registry.js');
  const { impactLevels } = await importLib('shared/reporting/impact-levels.js');
  return { pillarOrder, ...fixedTables.rules, impactLevels };
}
