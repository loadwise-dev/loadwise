import { describe, test } from 'node:test';
import { concurrentSamples, verifyFix } from './fix-verification.js';
import { performanceCases } from './fixtures/fix-verification/performance-cases.js';
import { performanceQueryCases } from './fixtures/fix-verification/performance-query-cases.js';
import { performanceIntegrityCases } from './fixtures/fix-verification/performance-integrity-cases.js';
import { performanceFlowCases } from './fixtures/fix-verification/performance-flow-cases.js';
import { performanceAddedCases } from './fixtures/fix-verification/performance-added-cases.js';
import { performanceOrmCases } from './fixtures/fix-verification/performance-orm-cases.js';
import { performanceHandlerCases } from './fixtures/fix-verification/performance-handler-cases.js';
import { performanceSchemaCases } from './fixtures/fix-verification/performance-schema-cases.js';
import type { FixVerificationCase } from './fix-verification-cases.js';

const allPerformanceCases: FixVerificationCase[] = [
  ...performanceCases,
  ...performanceQueryCases,
  ...performanceIntegrityCases,
  ...performanceFlowCases,
  ...performanceAddedCases,
  ...performanceOrmCases,
  ...performanceHandlerCases,
  ...performanceSchemaCases,
];

describe('performance fixes', { concurrency: concurrentSamples }, () => {
  test('the Vue list key edit leaves a readable component and clears its only finding', () =>
    verifyFix({
      pillar: 'performance',
      ruleId: 'vue-v-for-missing-key',
      files: {
        'View.vue': '<template><span v-for="item of items" v-bind:id="item.id" /></template>\n',
      },
    }));

  for (const { ruleId, files, policy, todo } of allPerformanceCases) {
    test(`the ${ruleId} fix compiles and removes its finding`, { todo }, () =>
      verifyFix({ pillar: 'performance', ruleId, files, policy }),
    );
  }
});
