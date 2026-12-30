import { describe, test } from 'node:test';
import { concurrentSamples, verifyFix } from './fix-verification.js';
import { accessibilityCases } from './fixtures/fix-verification/accessibility-cases.js';

describe('accessibility fixes', { concurrency: concurrentSamples }, () => {
  for (const { ruleId, files, policy, todo } of accessibilityCases) {
    test(`the ${ruleId} fix compiles and removes its finding`, { todo }, () =>
      verifyFix({ pillar: 'accessibility', ruleId, files, policy }),
    );
  }

  for (const file of ['App.tsx', 'App.jsx']) {
    test(`a reviewed correction to a quoted JSX role in ${file} compiles and removes its finding`, () =>
      verifyFix({
        pillar: 'accessibility',
        ruleId: 'a11y-invalid-aria',
        files: { [file]: 'export const view = <div role="buton" />;\n' },
      }));
  }
});
