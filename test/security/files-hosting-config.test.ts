import assert from 'node:assert/strict';
import { test } from 'node:test';
import { secReport } from './helpers.js';

test('the project scan reads hosting files', (context) => {
  const { findings } = secReport(context, { _redirects: '/out/* https://:splat 302\n' });
  const finding = findings.find(({ ruleId }) => ruleId === 'hosting-redirect-external-wildcard');
  assert.equal(finding?.line, 1);
});
