// Shared fixtures for the object-filter row-scope policy tests.
import assert from 'node:assert/strict';
import { validateQueryPolicy } from '../../lib/performance/query-loops/query-policy.js';
import { lint } from './helpers.js';

const scope = { field: 'organizationId', from: '@app/auth', export: 'requireOrg' };
const auth = { 'node_modules/@app/auth/index.d.ts': 'export declare function requireOrg(): string;' };

// Lines ending in `// report` expect a default finding, `// contextual` a contextual one.
function assertScopeFindings(ruleId: string, source: string, files: Record<string, string>, policyInput: object) {
  const expected = source.split('\n').flatMap((text, index) => {
    if (text.endsWith('// report')) return [[index + 1, false]];
    if (text.endsWith('// contextual')) return [[index + 1, true]];
    return [];
  });
  const found = lint(source, { ...auth, ...files }, validateQueryPolicy(policyInput)).filter(
    (finding) => finding.ruleId === ruleId,
  );
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    expected,
  );
  return found;
}

export { assertScopeFindings, scope };
