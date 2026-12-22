import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadQueryPolicy } from '../../../lib/shared/query-policy.js';
import { tempDirectory } from '../../shared/temp-project.js';

test('the policy loader accepts a list of helper names and rejects anything else', (context) => {
  const directory = tempDirectory(context, 'loadwise-policy-');
  const load = (policy: unknown) => {
    const filename = path.join(directory, 'policy.json');
    fs.writeFileSync(filename, JSON.stringify(policy));
    return loadQueryPolicy(filename);
  };
  assert.deepEqual(load({ fireAndForget: ['trackEvent'] }).fireAndForget, ['trackEvent']);
  assert.throws(() => load({ fireAndForget: [] }), /fireAndForget requires a nonempty array/);
  assert.throws(() => load({ fireAndForget: ['not a name'] }), /fireAndForget requires a nonempty array/);
  assert.throws(() => load({ fireAndForget: 'trackEvent' }), /fireAndForget requires a nonempty array/);
});
