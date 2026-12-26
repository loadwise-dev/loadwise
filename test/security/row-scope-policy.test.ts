import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadQueryPolicy, validateQueryPolicy } from '../../lib/shared/query-policy.js';
import { tempDirectory } from '../shared/temp-project.js';

const scope = { field: 'organizationId', from: '@app/auth', export: 'requireOrg' };

test('row-scope policies accept the new ORM sections and reject malformed entries', () => {
  for (const section of [
    'typeormScopes',
    'sequelizeScopes',
    'mongooseScopes',
    'mongodbScopes',
    'mikroOrmScopes',
    'knexScopes',
  ]) {
    assert.deepEqual(validateQueryPolicy({ [section]: { Invoice: scope } }), { [section]: { Invoice: scope } });
    assert.throws(() => validateQueryPolicy({ [section]: { Invoice: { field: 'organizationId' } } }), /Invalid/);
  }
  const qualifiedKnex = { knexScopes: { 'billing.invoice': scope } };
  assert.deepEqual(validateQueryPolicy(qualifiedKnex), qualifiedKnex);
  assert.throws(() => validateQueryPolicy({ knexScopes: { 'billing.invoice.invalid': scope } }), /Invalid/);
});

test('a Drizzle scope names its table, field and trusted modules', (context) => {
  const filename = path.join(tempDirectory(context, 'loadwise-drizzle-policy-'), 'policy.json');
  const drizzleScope = { ...scope, tableFrom: '@app/schema' };
  const policy = { drizzleScopes: { invoices: drizzleScope } };
  fs.writeFileSync(filename, JSON.stringify(policy));
  assert.deepEqual(loadQueryPolicy(filename), policy);
  for (const field of ['org-id', 'جهة', 'AND', 'OR', 'NOT']) {
    const custom = { drizzleScopes: { invoices: { ...drizzleScope, field } } };
    fs.writeFileSync(filename, JSON.stringify(custom));
    assert.deepEqual(loadQueryPolicy(filename), custom);
  }
  for (const invalid of [
    null,
    {},
    { invoices: { ...drizzleScope, tableFrom: './schema' } },
    { invoices: { ...drizzleScope, tableFrom: undefined } },
    { invoices: { ...drizzleScope, table: 'unexpected' } },
  ]) {
    fs.writeFileSync(filename, JSON.stringify({ drizzleScopes: invalid }));
    assert.throws(() => loadQueryPolicy(filename), TypeError);
  }
});

test('Kysely scope policy rejects unstable identifiers and incomplete policy entries', () => {
  assert.throws(
    () => validateQueryPolicy({ kyselyScopes: { invoice: { field: 'scope.id' } } }),
    /Invalid kyselyScopes/,
  );
});
