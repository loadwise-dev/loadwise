import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { isRecord } from '../../lib/shared/system/is-record.js';
import { maintPolicyRun, queryPolicyRun } from './maint-policy-run.js';
import { tempDirectory } from './temp-project.js';
import type { TestContext } from 'node:test';

const schema: unknown = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.config.schema.json'), 'utf8'));

function schemaRecord(value: unknown, ...keys: string[]): Record<string, unknown> {
  let current = value;
  for (const key of keys) {
    assert.ok(isRecord(current), 'Expected a schema object before ' + key);
    current = current[key];
  }
  assert.ok(isRecord(current), 'Expected a schema object at ' + keys.join('.'));
  return current;
}

// Asks a performance run whether it accepts a query policy, and returns why when it does not.
function queryPolicyChecker(context: TestContext) {
  const directory = tempDirectory(context, 'loadwise-query-policy-schema-');
  const file = path.join(directory, 'policy.json');
  return (policy: unknown) => {
    fs.writeFileSync(file, JSON.stringify(policy));
    const run = queryPolicyRun(directory, file);
    return run.status === 2 ? run.stderr : undefined;
  };
}

test('scope schemas distinguish Drizzle table imports, Knex qualified names and Prisma operators', (context) => {
  const refusal = queryPolicyChecker(context);
  const performance = schemaRecord(schema, 'properties', 'performance', 'properties');
  const ordinary = schemaRecord(schema, 'definitions', 'queryScope');
  assert.deepEqual(ordinary.required, ['field', 'export', 'from']);
  assert.equal(ordinary.additionalProperties, false);
  assert.deepEqual(schemaRecord(schema, 'definitions', 'drizzleScope').required, [
    'field',
    'export',
    'from',
    'tableFrom',
  ]);
  assert.equal(schemaRecord(performance, 'typeormScopes').$ref, '#/definitions/queryScopes');
  const knexPattern = schemaRecord(performance, 'knexScopes', 'propertyNames').pattern;
  assert.ok(typeof knexPattern === 'string');
  assert.match('public.orders', new RegExp(knexPattern));
  assert.doesNotMatch('public.orders.id', new RegExp(knexPattern));
  const scope = { field: 'tenantId', export: 'tenant', from: '@app/auth' };
  assert.equal(refusal({ knexScopes: { 'public.orders': scope } }), undefined);
  assert.match(refusal({ drizzleScopes: { orders: scope } }) ?? '', /Invalid drizzleScopes/);
  assert.match(refusal({ prismaScopes: { orders: { ...scope, field: 'AND' } } }) ?? '', /logical filters/);
});

test('fireAndForget accepts the same names in the schema and query policy', (context) => {
  const refusal = queryPolicyChecker(context);
  const names = schemaRecord(schema, 'properties', 'performance', 'properties', 'fireAndForget', 'items');
  assert.equal(names.type, 'string');
  assert.ok(typeof names.pattern === 'string');
  const pattern = new RegExp(names.pattern);
  for (const name of ['enqueue2', '_emit', 'Log']) {
    assert.match(name, pattern);
    assert.equal(refusal({ fireAndForget: [name] }), undefined);
  }
  for (const name of ['', 'events.emit', '2post', 'queue-job', 'push ']) {
    assert.doesNotMatch(name, pattern);
    assert.match(refusal({ fireAndForget: [name] }) ?? '', /fireAndForget/);
  }
});

// Writes a maintainability policy and asks a maintainability run whether it accepts it.
function policyRunner(context: TestContext) {
  const directory = tempDirectory(context, 'loadwise-policy-schema-');
  return (policy: unknown) => {
    const file = path.join(directory, 'policy.json');
    fs.writeFileSync(file, JSON.stringify(policy));
    return maintPolicyRun(directory, file);
  };
}

test('maintainability schemas require placement and access inputs and positive limits', (context) => {
  const run = policyRunner(context);
  const policy = schemaRecord(schema, 'properties', 'maintainability', 'properties');
  assert.deepEqual(schemaRecord(policy, 'placement', 'items').required, ['suffix', 'under']);
  assert.deepEqual(schemaRecord(policy, 'dataAccess').required, ['modules', 'allowIn']);
  assert.equal(schemaRecord(policy, 'limits').additionalProperties, false);
  assert.equal(schemaRecord(schema, 'definitions', 'sizeLimit').minimum, 1);
  const complete = run({
    placement: [{ suffix: '.model.ts', under: ['src'] }],
    dataAccess: { modules: ['pg', './src/db'], allowIn: ['src/data'] },
    limits: { largeClassMembers: 1 },
  });
  assert.equal(complete.status, 0, complete.stderr);
  assert.equal(run({ limits: { longParameterCount: 0 } }).status, 2);
});

test('fix change lines and refused finding locations are one-based', () => {
  const checker = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.checker.schema.json'), 'utf8'));
  const fix = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.fix.schema.json'), 'utf8'));
  const finding = schemaRecord(checker, 'definitions', 'finding', 'properties');
  assert.equal(schemaRecord(finding, 'fix', 'properties', 'changes', 'items', 'properties', 'line').minimum, 1);
  assert.equal(schemaRecord(fix, 'properties', 'notApplied', 'items', 'properties', 'line').minimum, 1);
});

test('packed parallelReads schema exposes and enforces the runtime group fields', (context) => {
  const refusal = queryPolicyChecker(context);
  const groups = schemaRecord(schema, 'properties', 'performance', 'properties', 'parallelReads');
  assert.equal(groups.minItems, 1);
  const item = schemaRecord(groups, 'items');
  assert.equal(item.type, 'object');
  assert.equal(item.additionalProperties, false);
  assert.deepEqual(Object.keys(schemaRecord(item, 'properties')).sort(), ['exports', 'from']);
  assert.ok(Array.isArray(item.required));
  assert.deepEqual([...item.required].sort(), ['exports', 'from']);
  const from = schemaRecord(item, 'properties', 'from');
  const names = schemaRecord(item, 'properties', 'exports');
  assert.equal(from.type, 'string');
  assert.equal(names.type, 'array');
  assert.equal(names.minItems, 2);
  assert.equal(names.uniqueItems, true);
  const name = schemaRecord(names, 'items');
  assert.equal(name.type, 'string');

  assert.ok(typeof from.pattern === 'string' && typeof name.pattern === 'string');
  const moduleName = new RegExp(from.pattern);
  const exportedName = new RegExp(name.pattern);
  const valid = { from: '@app/reads', exports: ['fetchUser', 'fetchPosts'] };
  assert.ok(moduleName.test(valid.from) && valid.exports.every((name) => exportedName.test(name)));
  assert.equal(refusal({ parallelReads: [valid] }), undefined);
  assert.equal(moduleName.test('./reads'), false);
  assert.equal(exportedName.test('fetch-posts'), false);

  for (const groups of [
    [],
    [{ from: './reads', exports: valid.exports }],
    [{ from: valid.from, exports: ['fetchUser', 'fetch-posts'] }],
    [{ from: valid.from, exports: ['fetchUser', 'fetchUser'] }],
    [{ ...valid, exports: ['fetchUser'] }],
    [{ from: 42, exports: valid.exports }],
    [{ from: valid.from, exports: [true, 'fetchPosts'] }],
    [{ ...valid, extra: true }],
  ]) {
    assert.match(refusal({ parallelReads: groups }) ?? '', /parallelReads/);
  }
});

test('maintainability excludes accept project paths and reject the project root', () => {
  const item = schemaRecord(schema, 'properties', 'maintainability', 'properties', 'exclude', 'items');
  assert.equal(item.$ref, '#/definitions/projectRelativePath');
  const entry = schemaRecord(schema, 'definitions', 'projectRelativePath');
  assert.equal(entry.type, 'string');
  const forbidden = schemaRecord(entry, 'not').pattern;
  assert.ok(typeof entry.pattern === 'string' && typeof forbidden === 'string');
  const accepted = new RegExp(entry.pattern);
  const excluded = new RegExp(forbidden);
  const accepts = (value: string) => accepted.test(value) && !excluded.test(value);
  for (const value of ['generated/', './src/generated', 'src\\generated\\', 'src/example.ts'])
    assert.equal(accepts(value), true, value);
  for (const value of ['', '.', './.', '.\\.\\', '../src', '/absolute', 'C:\\src', 'src//generated', 'a\0b'])
    assert.equal(accepts(value), false, value);
});

test('packed boundaries schema exposes and enforces the runtime folder fields', (context) => {
  const run = policyRunner(context);
  const boundaries = schemaRecord(schema, 'properties', 'maintainability', 'properties', 'boundaries');
  assert.equal(boundaries.type, 'array');
  const item = schemaRecord(boundaries, 'items');
  assert.equal(item.type, 'object');
  assert.equal(item.additionalProperties, false);
  assert.deepEqual(Object.keys(schemaRecord(item, 'properties')).sort(), ['disallow', 'from']);
  assert.ok(Array.isArray(item.required));
  assert.deepEqual([...item.required].sort(), ['disallow', 'from']);
  const from = schemaRecord(item, 'properties', 'from');
  const disallow = schemaRecord(item, 'properties', 'disallow');
  assert.equal(disallow.type, 'array');
  assert.equal(disallow.minItems, 1);
  assert.equal(from.$ref, '#/definitions/projectRelativeFolder');
  assert.equal(schemaRecord(disallow, 'items').$ref, from.$ref);

  const folder = schemaRecord(schema, 'definitions', 'projectRelativeFolder');
  assert.equal(folder.type, 'string');
  assert.ok(Array.isArray(folder.anyOf));
  const pathPatterns = folder.anyOf.map((entry: unknown) => {
    const branch = schemaRecord(entry);
    const { pattern, not } =
      branch.$ref === '#/definitions/projectRelativePath'
        ? schemaRecord(schema, 'definitions', 'projectRelativePath')
        : branch;
    assert.ok(typeof pattern === 'string');
    const accepted = new RegExp(pattern);
    if (not === undefined) return { accepted, excluded: undefined };
    const forbidden = schemaRecord(not).pattern;
    assert.ok(typeof forbidden === 'string');
    return { accepted, excluded: new RegExp(forbidden) };
  });
  const acceptedBySchema = (value: string) =>
    pathPatterns.some(({ accepted, excluded }) => accepted.test(value) && !excluded?.test(value));
  const acceptedFolders = ['src/domain', './src/http/', 'src\\http', '.', './.', 'src\n', 'src\n/child'];
  for (const value of acceptedFolders) {
    assert.equal(acceptedBySchema(value), true, value);
  }
  // One run accepts every folder spelling at once.
  const accepted = run({ boundaries: acceptedFolders.map((value) => ({ from: value, disallow: [value] })) });
  assert.equal(accepted.status, 0, accepted.stderr);
  for (const value of [
    '',
    '/outside',
    'C:\\outside',
    '../outside',
    'src/../other',
    'src//other',
    './',
    'a\0b',
    'src\n/',
    'src\u2028\\',
  ]) {
    assert.equal(acceptedBySchema(value), false, value);
    const refused = run({ boundaries: [{ from: value, disallow: [value] }] });
    assert.equal(refused.status, 2, value);
    assert.match(refused.stderr, /relative path/, value);
  }

  const example = [{ from: 'src/domain', disallow: ['src/http'] }];
  assert.equal(run({ boundaries: example }).status, 0);
  assert.equal(run({ boundaries: [] }).status, 0);
  for (const rule of [
    { from: false, disallow: ['src/http'] },
    { from: 'src/domain', disallow: 'src/http' },
    { from: 'src/domain', disallow: [] },
    { from: 'src/domain', disallow: [false] },
    { from: 'src/domain', disallow: ['src/http'], extra: true },
  ]) {
    assert.equal(run({ boundaries: [rule] }).status, 2, JSON.stringify(rule));
  }
});
