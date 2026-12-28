// Every rule id with a registered fix builder is either verified by a case table or listed in
// NOT_YET_VERIFIED.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { securityCases } from './fixtures/fix-verification/security-cases.js';
import { performanceCases } from './fixtures/fix-verification/performance-cases.js';
import { performanceQueryCases } from './fixtures/fix-verification/performance-query-cases.js';
import { performanceIntegrityCases } from './fixtures/fix-verification/performance-integrity-cases.js';
import { performanceFlowCases } from './fixtures/fix-verification/performance-flow-cases.js';
import { performanceAddedCases } from './fixtures/fix-verification/performance-added-cases.js';
import { performanceOrmCases } from './fixtures/fix-verification/performance-orm-cases.js';
import { performanceHandlerCases } from './fixtures/fix-verification/performance-handler-cases.js';
import { performanceSchemaCases } from './fixtures/fix-verification/performance-schema-cases.js';
import { reliabilityCases } from './fixtures/fix-verification/reliability-cases.js';
import { accessibilityCases } from './fixtures/fix-verification/accessibility-cases.js';
import { maintainabilityCases } from './fixtures/fix-verification/maintainability-cases.js';
import { notYetVerified as NOT_YET_VERIFIED } from './fixtures/fix-verification/not-yet-verified.js';

// The tables the Go engine embeds name every rule with a fix generator.
const finishData: { sitefix: { javaScriptRules: string[] }; maint: { fixRuleIds: string[] } } = JSON.parse(
  fs.readFileSync(packagePath('engine/internal/finish/data/finish-data.json'), 'utf8'),
);

// The maintainability usage inventory emits the unused-export review edits directly.
const registered = ['unused-export', ...finishData.sitefix.javaScriptRules, ...finishData.maint.fixRuleIds];
// These runtime fixtures exercise the real CLI and explicit approval, beyond type-check and rescan.
// Vue templates are verified through preview, explicit apply and markup rescan in the frontend CLI fixture.
const cliVerified = ['unused-export', 'angular-subscribe-without-cleanup', 'vue-v-for-missing-key'];
const verified = new Set([
  ...cliVerified,
  ...[
    ...securityCases,
    ...performanceCases,
    ...performanceQueryCases,
    ...performanceIntegrityCases,
    ...performanceFlowCases,
    ...performanceAddedCases,
    ...performanceOrmCases,
    ...performanceHandlerCases,
    ...performanceSchemaCases,
    ...reliabilityCases,
    ...accessibilityCases,
    ...maintainabilityCases,
  ].map(({ ruleId }) => ruleId),
]);

test('every rule id with a fix builder is verified or listed in NOT_YET_VERIFIED', () => {
  const unaccounted = registered.filter((ruleId) => !verified.has(ruleId) && !(ruleId in NOT_YET_VERIFIED));
  assert.deepEqual(unaccounted, [], 'add a verification sample, or list the rule id in not-yet-verified.ts');
});

test('NOT_YET_VERIFIED lists only registered builders that no sample covers, each with a reason', () => {
  for (const [ruleId, reason] of Object.entries(NOT_YET_VERIFIED)) {
    assert.ok(registered.includes(ruleId), `${ruleId} has no registered fix builder any more`);
    assert.ok(!verified.has(ruleId), `${ruleId} is verified now; remove it from NOT_YET_VERIFIED`);
    assert.ok(reason.length > 0, `${ruleId} needs a reason`);
  }
});

test('every verification sample names a rule with a registered fix builder', () => {
  for (const ruleId of verified) assert.ok(registered.includes(ruleId), `${ruleId} has no registered fix builder`);
});
