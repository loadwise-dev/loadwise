// Regenerates registry.json, the rule and option tables lwconfig reads, from a built Loadwise dist folder:
//
//   node engine/internal/plan/lwconfig/gen_registry.mjs <dist folder>
//
// The tables are what the Node CLI computes from lib/shared/rule-registry.ts, lib/shared/reporting/pillar-rules.ts,
// lib/shared/review-first-rules.ts, lib/shared/config-rule-validation.ts, lib/shared/check-options.ts,
// lib/shared/fix/fix-usage.ts and lib/shared/system/sentry.ts. Arrays keep the insertion order of the Node sets.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const dist = path.resolve(process.argv[2] ?? 'dist');
const load = (relative) => import(pathToFileURL(path.join(dist, 'lib', relative)).href);

const registry = await load('shared/rule-registry.js');
const pillarRules = await load('shared/reporting/pillar-rules.js');
const reviewFirst = await load('shared/review-first-rules.js');
const config = await load('shared/config.js');
const checkOptions = await load('shared/check-options.js');
const fixUsage = await load('shared/fix/fix-usage.js');
const commandHelp = await load('shared/command-help.js');
const performance = await load('shared/rules/performance/rule-ids.js');
const reliability = await load('shared/rules/reliability/rule-ids.js');
const security = await load('shared/rules/security/rule-ids.js');
const maintainability = await load('shared/rules/maintainability/rule-ids.js');

const sentrySource = fs.readFileSync(path.join(dist, 'lib', 'shared', 'system', 'sentry.js'), 'utf8');
const expected = /^const EXPECTED_CLI_ERROR_RE = \/(.*)\/;$/m.exec(sentrySource);
if (!expected) throw new Error('EXPECTED_CLI_ERROR_RE not found in sentry.js');

const pillars = registry.pillarOrder.map((pillar) => {
  const rules = registry.rulesByPillar[pillar];
  return {
    name: pillar,
    knownRules: [...rules.knownRules],
    impactRules: Object.keys(rules.impactByRule),
    contractRules: [...rules.contractRules],
  };
});

const data = {
  pillars,
  subcommandScanRules: [...registry.subcommandScanRules],
  polyglotRules: {
    performance: [...performance.polyglotRules],
    reliability: [...reliability.polyglotRules],
    security: [...security.polyglotRules],
  },
  configuredRuleIds: [...pillarRules.configuredRuleIds()],
  maintainabilityChangedModeRules: [...maintainability.crossFileRules, ...maintainability.partiallyCheckedRules],
  defaultAdmittedRules: [...reviewFirst.defaultAdmittedRules],
  reviewFirstRules: [...reviewFirst.reviewFirstRules],
  ruleOptionSchemas: config.ruleOptionSchemas,
  checkOptions: Object.entries(checkOptions.checkOptions).map(([name, option]) => ({ name, ...option })),
  fixOptionNames: commandHelp.helpOptionNames(fixUsage.fixUsage),
  expectedCliError: expected[1],
  // Checks for the Go side: what Node computes from these tables for a project without a config.
  unrunnableHiddenRules: reviewFirst.unrunnableHiddenRules({ mayShowHiddenRule: () => false }),
};

const target = path.join(path.dirname(new URL(import.meta.url).pathname.replace(/^\/(\w:)/, '$1')), 'registry.json');
fs.writeFileSync(target, JSON.stringify(data, null, 1) + '\n');
console.log('wrote ' + target);
