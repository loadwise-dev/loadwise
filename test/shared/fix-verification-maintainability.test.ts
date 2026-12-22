import { describe, test } from 'node:test';
import { concurrentSamples, verifyFix } from './fix-verification.js';
import { maintainabilityCases } from './fixtures/fix-verification/maintainability-cases.js';

describe('maintainability fixes', { concurrency: concurrentSamples }, () => {
  for (const { ruleId, files, policy, todo } of maintainabilityCases) {
    test(`the ${ruleId} fix compiles and removes its finding`, { todo }, () =>
      verifyFix({ pillar: 'maintainability', ruleId, files, policy }),
    );
  }
});
