// Regenerates registry.json, the rule and option tables lwconfig reads, from this checkout's built dist folder:
//
//   node engine/internal/plan/lwconfig/gen_registry.mjs [--check]
//
// The tables are what the Node CLI computes from lib/shared/rule-registry.ts, lib/shared/reporting/pillar-rules.ts,
// lib/shared/review-first-rules.ts, lib/shared/config-rule-validation.ts, lib/shared/check-options.ts,
// and lib/shared/system/sentry.ts, and the options `loadwise fix --help` names. Arrays keep the insertion order of the Node sets.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';
import { writeGenerated } from '../../../../scripts/go-engine/generated-file.mjs';

const { values } = parseArgs({ options: { check: { type: 'boolean' } } });
const dist = path.join(import.meta.dirname, '../../../../dist');
const load = (relative) => import(pathToFileURL(path.join(dist, 'lib', relative)).href);

const registry = await load('shared/rule-registry.js');
const pillarRules = await load('shared/reporting/pillar-rules.js');
const reviewFirst = await load('shared/review-first-rules.js');
const config = await load('shared/config.js');
const checkOptions = await load('shared/check-options.js');
const fixHelp = fs.readFileSync(new URL('../../clihelp/texts/fix.txt', import.meta.url), 'utf8');
const performance = await load('shared/rules/performance/rule-ids.js');
const reliability = await load('shared/rules/reliability/rule-ids.js');
const security = await load('shared/rules/security/rule-ids.js');
const maintainability = await load('shared/rules/maintainability/rule-ids.js');

const { EXPECTED_CLI_ERROR_RE } = await load('shared/system/sentry.js');
if (EXPECTED_CLI_ERROR_RE.flags) throw new Error('The Go registry does not support flags on EXPECTED_CLI_ERROR_RE.');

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
  fixOptionNames: [...new Set(fixHelp.match(/--[a-z][a-z0-9-]*/g))].map((option) => option.slice(2)),
  expectedCliError: EXPECTED_CLI_ERROR_RE.source,
};

const target = fileURLToPath(new URL('registry.json', import.meta.url));
await writeGenerated(target, data, {
  check: values.check,
  command: 'node engine/internal/plan/lwconfig/gen_registry.mjs',
});
