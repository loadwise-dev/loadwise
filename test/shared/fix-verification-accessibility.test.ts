import { describe, test } from 'node:test';
import { concurrentSamples, verifyFix } from './fix-verification.js';
import { accessibilityCases } from './fixtures/fix-verification/accessibility-cases.js';

describe('accessibility fixes', { concurrency: concurrentSamples }, () => {
  for (const { ruleId, files, policy, todo } of accessibilityCases) {
    test(`the ${ruleId} fix compiles and removes its finding`, { todo }, () =>
      verifyFix({ pillar: 'accessibility', ruleId, files, policy }),
    );
  }

  test('a reviewed correction to a quoted JSX role compiles and removes its finding', () =>
    verifyFix({
      pillar: 'accessibility',
      ruleId: 'a11y-invalid-aria',
      files: { 'App.tsx': 'export const view = <div role="buton" />;\n' },
    }));
});
