import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { applyFixes } from '../../lib/performance/cli/fix-cli.js';
import { scanWithFixes, requireFix, withSecurity } from '../performance/site-fix-helpers.js';

const source = [
  'export const database = {',
  '  host: process.env.DB_HOST,',
  '  // verification is skipped for the self-signed certificate',
  '  ssl: { rejectUnauthorized: false },',
  '};',
  '',
].join('\n');

test('the TLS verification fix is review-only, names the CA prerequisite and never runs under --fix --yes', async (context) => {
  const { findings } = scanWithFixes(context, { 'src/database.config.ts': source }, { analyzers: withSecurity });
  const [finding] = findings.filter(({ ruleId }) => ruleId === 'tls-verification-disabled');
  assert.ok(finding, 'the finding is kept');
  const fix = requireFix(finding);
  assert.equal(fix.requiresReview, true);
  assert.match(fix.note ?? '', /CA certificate \(`ca`\)/);
  assert.ok(finding.file);
  await applyFixes([finding], { all: true });
  assert.equal(fs.readFileSync(finding.file, 'utf8'), source, '--yes leaves the verification option alone');
});

test('a crypto-js cipher finding gets no aes-256-gcm rewrite of its message argument', (context) => {
  const files = {
    'src/seal.ts': [
      "import CryptoJS from 'crypto-js';",
      "export const sealed = CryptoJS.DES.encrypt('hello', 'key');",
      '',
    ].join('\n'),
  };
  const { findings } = scanWithFixes(context, files, { analyzers: withSecurity });
  const [finding] = findings.filter(({ ruleId }) => ruleId === 'insecure-cipher');
  assert.ok(finding, 'the finding is kept');
  assert.equal(finding.fix, undefined);
});

test('a crypto-js ECB finding inside an immediately invoked function rewrites no enclosing call', (context) => {
  const files = {
    'src/seal.ts': [
      "import CryptoJS from 'crypto-js';",
      'declare const key: string;',
      'export const sealed = (function seal(message: string) {',
      '  return CryptoJS.AES.encrypt(message, key, {',
      '    mode: CryptoJS.mode.ECB,',
      '  });',
      "})('hello');",
      '',
    ].join('\n'),
  };
  const { findings } = scanWithFixes(context, files, { analyzers: withSecurity });
  const [finding] = findings.filter(({ ruleId }) => ruleId === 'insecure-cipher');
  assert.ok(finding, 'the finding is kept');
  assert.equal(finding.fix, undefined);
});

test('a nanoid/non-secure finding gets no Math.random randomInt rewrite', (context) => {
  const files = {
    'src/codes.js': [
      "import { customAlphabet } from 'nanoid/non-secure';",
      "import { randomUUID } from 'node:crypto';",
      "const makeCode = customAlphabet('0123456789', 6);",
      'export const resetCode = Math.floor(makeCode() * 100);',
      'export const requestId = randomUUID();',
      '',
    ].join('\n'),
  };
  const { findings } = scanWithFixes(context, files, { analyzers: withSecurity });
  const [finding] = findings.filter(({ ruleId }) => ruleId === 'insecure-random-for-secret');
  assert.ok(finding, 'the finding is kept');
  assert.equal(finding.fix, undefined);
});
