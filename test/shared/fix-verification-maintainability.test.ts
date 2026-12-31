import { describe, test } from 'node:test';
import { concurrentSamples, verifyFix } from './fix-verification.js';
import { maintainabilityCases } from './fixtures/fix-verification/maintainability-cases.js';

describe('maintainability fixes', { concurrency: concurrentSamples }, () => {
  test('automatic fixes converge across TSX and TypeScript sites with distinct offsets', () =>
    verifyFix({
      pillar: 'maintainability',
      ruleId: 'var-declaration',
      files: {
        'Counter.tsx': 'export function Counter() { var total = 0; return <span>{++total}</span>; }\r\n',
        'other.ts': 'export function count() { var total = 1; return ++total; }\n',
      },
    }));

  for (const { ruleId, files, policy, todo } of maintainabilityCases) {
    test(`the ${ruleId} fix compiles and removes its finding`, { todo }, () =>
      verifyFix({ pillar: 'maintainability', ruleId, files, policy }),
    );
  }
});
