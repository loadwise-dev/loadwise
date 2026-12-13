import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from './helpers.js';
import { checkSecrets } from '../../lib/security/files/secrets.js';
import { hasProviderCredential, providerTypeMarker } from '../../lib/security/provider-credentials.js';
import type { Finding } from '../../lib/shared/types.js';

// Fixture tokens are joined at run time so this file holds no token-shaped literal.
const randomBody = (length: number) =>
  'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIyN0'.repeat(Math.ceil(length / 38)).slice(0, length);
const base32Body = (length: number) => 'Q7ZR3KVX2MBW5LDT'.repeat(Math.ceil(length / 16)).slice(0, length);

const realTokens = {
  'OpenAI project API key': 'sk-proj-' + randomBody(64),
  'Anthropic API key': 'sk-ant-' + 'api03-' + randomBody(93),
  'AWS temporary access key id': 'ASIA' + base32Body(16),
  'SendGrid API key': 'SG.' + randomBody(22) + '.' + randomBody(43),
  'GitLab personal access token': 'glpat-' + randomBody(20),
  'Stripe webhook signing secret': 'whsec_' + randomBody(32),
  'npm access token': 'npm_' + randomBody(36),
  'Stripe restricted live key': 'rk_live_' + randomBody(30),
  'Slack token': 'xoxa-' + '2-' + randomBody(24),
} as const;

const placeholders = [
  'sk-proj-' + 'x'.repeat(64),
  'sk-proj-' + 'your-api-key-here-'.repeat(4),
  'sk-ant-' + 'api03-' + 'x'.repeat(93),
  'sk-ant-' + 'api03-' + 'example-'.repeat(13),
  'ASIA' + 'X'.repeat(16),
  'ASIAIOSFODNN7EXAMPLE',
  'SG.' + 'x'.repeat(22) + '.' + 'x'.repeat(43),
  'glpat-' + 'your-token-here-and-more',
  'whsec_' + 'changeme'.repeat(4),
  'npm_' + 'x'.repeat(36),
  'rk_live_' + 'x'.repeat(30),
  'xoxb-TODO-REPLACE-WITH-BOT-TOKEN',
  'xoxb-placeholder-token-goes-here',
  'xoxb-Project-Launch-Hub',
  'ghp_' + 'PLACEHOLDERtokenINSERTHERE1234567890',
  'sk-proj-PLACEHOLDER_PUT_A_REAL_PROJECT_KEY_HERE_xxx123',
  'ASIAPACIFICSOUTHEAST',
];

// A public prefix may show, but no run of this many consecutive characters of the secret body may.
const longestSafeRun = 6;
function sharesLongRun(message: string, token: string) {
  const body = token.replace(/^[A-Za-z]+[-_.]?/, '');
  for (let start = 0; start + longestSafeRun <= body.length; start++) {
    if (message.includes(body.slice(start, start + longestSafeRun))) return true;
  }
  return false;
}

function sourceFindings(source: string) {
  return lint(source).filter((finding: Finding) => finding.ruleId === 'hardcoded-secret');
}

test('the tracked-file scanner reports every shared provider format with its type marker only', () => {
  for (const [label, token] of Object.entries(realTokens)) {
    const findings = checkSecrets('config.yaml', `value: ${token}\n`);
    assert.equal(findings.length, 1, label);
    assert.ok(findings[0].message.startsWith(`${label} (`), `${label}: ${findings[0].message}`);
    assert.equal(sharesLongRun(JSON.stringify(findings), token), false, label);
  }
});

test('the source scanner reports the same provider formats', () => {
  for (const [label, token] of Object.entries(realTokens)) {
    assert.equal(sourceFindings(`export const key = '${token}';`).length, 1, label);
    assert.ok(hasProviderCredential(token), label);
  }
});

test('placeholder-looking provider values are ignored by both scanners', () => {
  for (const placeholder of placeholders) {
    assert.deepEqual(checkSecrets('config.yaml', `value: ${placeholder}\n`), [], placeholder);
    assert.deepEqual(sourceFindings(`export const key = '${placeholder}';`), [], placeholder);
  }
});

test('a real token whose body contains a short template word by chance is still reported', () => {
  const tokens = [
    'npm_' + randomBody(10) + 'xxx' + randomBody(23),
    'npm_' + randomBody(10) + 'TODO' + randomBody(22),
    'glpat-' + randomBody(8) + 'todo' + randomBody(12),
  ];
  for (const token of tokens) {
    assert.equal(hasProviderCredential(token), true, token);
    assert.equal(sourceFindings(`export const key = '${token}';`).length, 1, token);
  }
  assert.equal(hasProviderCredential('npm_' + randomBody(10) + 'xxxxxx' + randomBody(20)), false);
});

test('a real AWS key id without a digit is reported, but a words-only id is not', () => {
  const digitFreeKey = 'AKIA' + 'QZRKVXMBWLDTHNYC';
  assert.equal(sourceFindings(`export const key = '${digitFreeKey}';`).length, 1);
  assert.equal(checkSecrets('config.yaml', `value: ${digitFreeKey}\n`).length, 1);
  assert.equal(hasProviderCredential('ASIA' + 'QZRKVXMBWLDTHNYC'), true);
  assert.equal(hasProviderCredential('ASIA' + 'Q0ZR1KVX8MBW9LDT'), true);
  assert.equal(hasProviderCredential('AKIAPACIFICSOUTHEAST'), false);
});

test('a digit-free Stripe, GitHub or Google token is reported unless it reads like words', () => {
  const consonants = 'QwRtZpLkMnBvCxJhGfDsTrWqYcNbVmKl';
  const digitFreeTokens = [
    'sk_live_' + consonants.slice(0, 24),
    'rk_live_' + consonants.slice(0, 24),
    'ghp_' + consonants + 'HwKt',
    'AIza' + consonants + 'ZpL',
  ];
  for (const token of digitFreeTokens) {
    assert.equal(hasProviderCredential(token), true, token);
    assert.equal(checkSecrets('config.yaml', `value: ${token}\n`).length, 1, token);
  }
  assert.equal(hasProviderCredential('sk_live_' + 'ReadableOutreachAudienceNote'), false);
});

test('values with the wrong length or character set are not provider tokens', () => {
  const lookalikes = [
    'sk-proj-' + randomBody(20),
    'sk-proj-' + randomBody(30) + ' ' + randomBody(30),
    'sk-ant-api03-' + randomBody(20),
    'sk-ant-sid01-' + randomBody(93),
    'ASIA' + base32Body(12),
    'ASIA' + 'abcdefghijklmnop',
    'ghp_' + randomBody(30),
    'sk_live_' + randomBody(16),
    'rk_live_' + randomBody(16),
  ];
  for (const lookalike of lookalikes) assert.equal(hasProviderCredential(lookalike), false, lookalike);
});

test('only a value that is wholly a provider token yields a visible marker', () => {
  assert.equal(providerTypeMarker('ghp_' + randomBody(36)), 'ghp_');
  assert.equal(providerTypeMarker('sk-proj-' + randomBody(64)), 'sk-proj-');
  assert.equal(providerTypeMarker('ghp_hunter2'), undefined);
  assert.equal(providerTypeMarker('AKIAplainpassword'), undefined);
  assert.equal(providerTypeMarker('hunter2hunter2'), undefined);
});
