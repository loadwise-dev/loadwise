import assert from 'node:assert/strict';
import fs from 'node:fs';
import { test } from 'node:test';
import { parseConfigFile } from '../../lib/shared/config.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { modelGroups, modelSinkKinds } from '../../lib/shared/project-models.js';

function load(models: unknown) {
  return parseConfigFile('loadwise.config.json', JSON.stringify({ security: { models } }));
}

// The config error for `models`, or '' when the config is accepted.
function problemsOf(models: unknown): string {
  try {
    load(models);
    return '';
  } catch (error) {
    return error instanceof Error ? error.message : String(error);
  }
}

const sanitizer = { module: './src/urls', export: 'toSafePath', kinds: ['redirect', 'url'] };

test('security.models accepts every declaration kind', () => {
  const models = {
    sanitizers: [sanitizer, { module: '@team/security', export: 'Escaper', method: 'sql', kinds: ['sql'] }],
    validators: [
      { module: './src/urls.ts', export: 'isKnownHost', kinds: ['url'] },
      { module: './src/urls', export: 'isBlocked', kinds: ['url'], argument: 1, safeWhen: false },
      { module: '@/lib/urls', export: 'default', kinds: ['path'], safeWhen: 'returns' },
    ],
    rateLimiters: [{ module: './src/middleware', export: 'attempts' }],
    csrfProtections: [{ module: './src/middleware', export: 'originCheck' }],
    authChecks: [{ module: './src/session', export: 'Sessions', method: 'current' }],
  };
  assert.deepEqual(load(models).config.security?.models, models);
  assert.equal(problemsOf({}), '');
  for (const module of ['~/utils/paths', '$lib/server/urls', '#internal/urls', 'node:url'])
    assert.equal(problemsOf({ sanitizers: [{ ...sanitizer, module }] }), '', module);
});

test('security.models rejects an unknown sink kind and names the known ones', () => {
  const problems = problemsOf({ sanitizers: [{ ...sanitizer, kinds: ['redirect', 'request-forgery'] }] });
  assert.match(
    problems,
    /security\.models\.sanitizers\[0\]\.kinds has unknown sink kind "request-forgery"; use sql, nosql/,
  );
  assert.match(
    problemsOf({ sanitizers: [{ ...sanitizer, kinds: ['pth'] }] }),
    /unknown sink kind "pth".*Did you mean "path"\?/,
  );
  for (const kind of modelSinkKinds) assert.equal(problemsOf({ sanitizers: [{ ...sanitizer, kinds: [kind] }] }), '');
});

test('security.models reports each invalid entry with its position', () => {
  const invalid: [models: unknown, problem: RegExp][] = [
    [[], /security\.models must be an object/],
    [
      { limiters: [] },
      /unknown key "limiters" in security\.models\. Allowed keys: sanitizers, validators, rateLimiters/,
    ],
    [{ ratelimiters: [] }, /Did you mean "rateLimiters"\?/],
    [{ sanitizers: {} }, /security\.models\.sanitizers must be an array/],
    [
      { sanitizers: ['toSafePath'] },
      /security\.models\.sanitizers\[0\] must be an object with module, export, method, kinds/,
    ],
    [
      { sanitizers: [{ module: './src/urls', export: 'toSafePath' }] },
      /sanitizers\[0\]\.kinds must be a non-empty array/,
    ],
    [{ sanitizers: [{ ...sanitizer, kinds: [] }] }, /sanitizers\[0\]\.kinds must be a non-empty array/],
    [{ sanitizers: [{ ...sanitizer, kinds: ['url', 'url'] }] }, /sanitizers\[0\]\.kinds lists a sink kind twice/],
    [{ sanitizers: [{ ...sanitizer, safeWhen: true }] }, /unknown key "safeWhen" in security\.models\.sanitizers\[0\]/],
    [
      { rateLimiters: [{ module: './src/m', export: 'attempts', kinds: ['url'] }] },
      /unknown key "kinds" in security\.models\.rateLimiters\[0\]/,
    ],
    [{ sanitizers: [sanitizer, sanitizer] }, /security\.models\.sanitizers\[1\] is a duplicate declaration/],
    [
      { sanitizers: [{ ...sanitizer, module: '../shared/urls' }] },
      /sanitizers\[0\]\.module "\.\.\/shared\/urls" must be .* inside the project/,
    ],
    [{ sanitizers: [{ ...sanitizer, module: '/srv/app/urls' }] }, /sanitizers\[0\]\.module "\/srv\/app\/urls" must be/],
    [
      { sanitizers: [{ ...sanitizer, module: 'src\\urls' }] },
      /sanitizers\[0\]\.module must be a module specifier or a path starting with "\.\/"/,
    ],
    [{ sanitizers: [{ ...sanitizer, export: 'to-safe' }] }, /sanitizers\[0\]\.export must be an exported name/],
    [{ sanitizers: [{ ...sanitizer, export: '*' }] }, /sanitizers\[0\]\.export must be an exported name/],
    [{ sanitizers: [{ ...sanitizer, method: 3 }] }, /sanitizers\[0\]\.method must be a method name/],
    [{ validators: [{ ...sanitizer, argument: -1 }] }, /validators\[0\]\.argument must be a zero-based argument index/],
    [
      { validators: [{ ...sanitizer, argument: 1.5 }] },
      /validators\[0\]\.argument must be a zero-based argument index/,
    ],
    [
      { validators: [{ ...sanitizer, safeWhen: 'true' }] },
      /validators\[0\]\.safeWhen must be true, false or "returns"/,
    ],
  ];
  for (const [models, problem] of invalid) assert.match(problemsOf(models), problem);
});

test('a validator may be declared once per checked argument', () => {
  const validator = { module: './src/urls', export: 'isKnownHost', kinds: ['url'] };
  assert.equal(problemsOf({ validators: [validator, { ...validator, argument: 1 }] }), '');
  assert.match(
    problemsOf({ validators: [validator, { ...validator, argument: 0 }] }),
    /validators\[1\] is a duplicate/,
  );
});

// The scan cache keys a named config by the loaded config's JSON, so a declaration has to be part of it.
test('a changed declaration changes the loaded config the scan cache hashes', () => {
  const first = JSON.stringify(load({ sanitizers: [sanitizer] }));
  const second = JSON.stringify(load({ sanitizers: [{ ...sanitizer, kinds: ['redirect'] }] }));
  assert.match(first, /"toSafePath"/);
  assert.notEqual(first, second);
});

test('the shipped schema lists the sections and sink kinds the validator accepts', () => {
  const schema = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.config.schema.json'), 'utf8'));
  const sections = schema.properties.security.properties.models.properties;
  assert.deepEqual(Object.keys(sections), [...modelGroups]);
  for (const group of ['sanitizers', 'validators'])
    assert.deepEqual(sections[group].items.properties.kinds.items.enum, modelSinkKinds);
});

test('the shipped schema accepts and rejects the same module specifiers as the validator', () => {
  const schema = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.config.schema.json'), 'utf8'));
  const sections = schema.properties.security.properties.models.properties;
  const accepted = ['./src/urls', '~/utils/security', '$lib/server/validation', '@team/security', '#internal/urls'];
  const rejected = ['/etc/urls', 'C:/urls', '../urls', './src/../../urls', 'src urls'];
  for (const group of modelGroups) {
    const pattern = new RegExp(sections[group].items.properties.module.pattern, 'u');
    for (const module of accepted) {
      assert.equal(problemsOf({ sanitizers: [{ ...sanitizer, module }] }), '', module);
      assert.ok(pattern.test(module), `${group} schema accepts ${module}`);
    }
    for (const module of rejected) {
      assert.notEqual(problemsOf({ sanitizers: [{ ...sanitizer, module }] }), '', module);
      assert.ok(!pattern.test(module), `${group} schema rejects ${module}`);
    }
  }
});
