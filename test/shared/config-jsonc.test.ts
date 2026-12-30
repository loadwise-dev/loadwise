import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadQueryPolicy } from '../../lib/shared/query-policy.js';
import { loadConfig, parseConfigFile } from '../../lib/shared/config.js';
import { parseJsonc } from '../../lib/shared/system/jsonc-tree.js';
import { maintPolicyRun } from './maint-policy-run.js';
import { tempDirectory } from './temp-project.js';

test('explicit JSONC config preserves comment-like text in strings', (context) => {
  const directory = tempDirectory(context, 'loadwise-config-jsonc-');
  const config = {
    $schema: 'https://example.invalid/quoted"/*schema*/.json',
    checkers: ['maint'],
    rules: { 'large-module': 'warn' },
  };
  const filename = path.join(directory, 'loadwise.config.jsonc');
  const contents = [
    '/* Leading comment */ { ',
    '  "$schema": ' + JSON.stringify(config.$schema) + ', // Editor schema',
    '  /* A multiline comment can contain',
    '     { "checkers" */',
    '  "checkers": ["maint"],',
    '  "rules": { "large-module": "warn" }',
    '} /* trailing comment */',
  ].join('\r\n');
  fs.writeFileSync(filename, '\uFEFF' + contents);
  // A lone loadwise.config.jsonc is the project config.
  assert.deepEqual(loadConfig({ directory })?.config, config);
  assert.deepEqual(loadConfig({ directory, explicit: filename })?.config, config);

  const strictFilename = path.join(directory, 'loadwise.config.json');
  fs.writeFileSync(strictFilename, contents);
  assert.throws(() => loadConfig({ directory }), /Invalid JSON in /);
  assert.throws(() => loadConfig({ directory, explicit: strictFilename }), /Invalid JSON in /);
});

test('JSONC config keeps duplicate key and policy validation', () => {
  const text = String.raw`{ "rules": { "large-module": "warn", /* first */ "large\u002dmodule": "off" } }`;
  const secondKey = text.indexOf(String.raw`"large\u002dmodule"`) + 1;
  assert.throws(
    () => parseConfigFile('policy.jsonc', text),
    new RegExp('Duplicate config key at character ' + secondKey),
  );
  assert.throws(() => parseConfigFile('policy.jsonc', '{ "checkers": [/* typo */ "unknown"] }'), /unknown checker/);
});

test('JSONC config diagnoses syntax at its original location', () => {
  for (const [text, location] of [
    ['{\r\n  /* note */ "ignore": nope\r\n}', '2:24'],
    ['{\n  "checkers": ["maint",]\n}', '2:24'],
    ['{\n  /*/', '2:3'],
  ]) {
    assert.throws(
      () => parseConfigFile('policy.jsonc', text),
      new RegExp('Invalid JSONC in policy\\.jsonc:' + location),
    );
  }
});

test('strict JSON reports a leading comment or invalid whitespace before any later syntax error', () => {
  for (const invalid of ['// note', '/* note */', '\u00a0', '\v', '\f', '\u2028', '\uFEFF']) {
    assert.throws(
      () => parseConfigFile('strict.json', '\r\n  ' + invalid + '\r\n{broken}'),
      /Invalid JSON in strict\.json:2:3:/,
    );
  }
});

test('editor JSONC accepts a leading BOM and keeps offsets but rejects invalid whitespace', () => {
  const contents = '\uFEFF/* note */\r\n{ "tasks": ["\u00A0",], }';
  const parsed = parseJsonc(contents);
  assert.deepEqual(parsed?.value, { tasks: ['\u00A0'] });
  assert.equal(parsed?.start, contents.indexOf('{'));
  for (const invalid of ['\u00a0', '\uFEFF', '\v', '\f', '\u2028']) {
    assert.equal(parseJsonc('{' + invalid + '"tasks": []}'), undefined);
  }
});

test('policy files named .jsonc accept comments and other policy files stay strict JSON', (context) => {
  const directory = tempDirectory(context, 'loadwise-policy-jsonc-');
  const maintainability = path.join(directory, 'policy.jsonc');
  fs.writeFileSync(maintainability, '{ // Layering\n  "boundaries": [{ "from": "domain", "disallow": ["http"] }] }');
  assert.equal(maintPolicyRun(directory, maintainability).status, 0);
  const strictMaintainability = path.join(directory, 'strict.json');
  fs.writeFileSync(strictMaintainability, '{ // Layering\n  "boundaries": [] }');
  assert.match(maintPolicyRun(directory, strictMaintainability).stderr, /Invalid JSON/);

  const query = path.join(directory, 'query-policy.jsonc');
  const byteOrderMark = String.fromCodePoint(0xfeff);
  fs.writeFileSync(query, byteOrderMark + '{ /* tenant */ "fireAndForget": ["track"] }');
  assert.deepEqual(loadQueryPolicy(query), { fireAndForget: ['track'] });
  fs.writeFileSync(query, '{ "fireAndForget": ["track"], /* again */ "fireAndForget": ["log"] }');
  assert.throws(() => loadQueryPolicy(query), /Duplicate query policy key/);
  fs.writeFileSync(query, '{\n  /* note */ "fireAndForget": nope\n}');
  assert.throws(() => loadQueryPolicy(query), /Invalid JSONC in .*query-policy\.jsonc:2:/);

  const strict = path.join(directory, 'policy.json');
  fs.writeFileSync(strict, '{ // tenant\n  "fireAndForget": ["track"] }');
  assert.throws(() => loadQueryPolicy(strict), /Query policy file contains invalid JSON/);
});
