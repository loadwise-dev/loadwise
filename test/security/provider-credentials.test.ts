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
  'OpenAI API key': 'sk-' + randomBody(20) + 'T3BlbkFJ' + randomBody(20),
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
    'sk-' + randomBody(48),
    'sk-' + randomBody(19) + 'T3BlbkFJ' + randomBody(20),
    'task-' + randomBody(20) + 'T3BlbkFJ' + randomBody(20),
  ];
  for (const lookalike of lookalikes) assert.equal(hasProviderCredential(lookalike), false, lookalike);
});

const twilioKey = 'SK' + 'a3f9c27e5b1d4086f2e7c9b05d1a8e34';
const twilioAccountSid = 'AC' + '7d2e9f4a1c6b3058e4d7a2c91f0b6e35';

test('a Twilio API key is reported only with a Twilio word or account SID nearby', () => {
  for (const text of [
    `TWILIO_API_KEY=${twilioKey}\n`,
    `twilio:\n  account: ${twilioAccountSid}\n  key: ${twilioKey}\n`,
    `account: ${twilioAccountSid}\nname: sms\nkey: ${twilioKey}\n`,
  ]) {
    const findings = checkSecrets('config.yaml', text);
    assert.equal(findings.length, 1, text);
    assert.ok(findings[0].message.startsWith('Twilio API key (SK'), findings[0].message);
    // The SK value is the key's SID, an identifier rather than secret material, so it is never confirmed.
    assert.equal(findings[0].confidence, undefined, text);
    assert.equal(sharesLongRun(JSON.stringify(findings), twilioKey), false);
  }
  const source = sourceFindings(`const client = twilio(accountSid, '${twilioKey}', secret);`);
  assert.equal(source.length, 1);
  assert.equal(source[0].confidence, undefined);
  assert.equal(hasProviderCredential(`Twilio key ${twilioKey}`), true);
});

test('an SK-prefixed hex value without Twilio context, or a filler one, is not a provider token', () => {
  const farAway = ['twilio: true', 'a: 1', 'b: 2', 'c: 3', 'd: 4', `digest: ${twilioKey}`].join('\n');
  for (const text of [`digest: ${twilioKey}\n`, farAway, `TWILIO_API_KEY=SK${'0'.repeat(32)}\n`]) {
    assert.deepEqual(checkSecrets('config.yaml', text), [], text);
  }
  assert.deepEqual(sourceFindings(`export const digest = '${twilioKey}';`), []);
  assert.equal(hasProviderCredential(twilioKey), false);
});

test('a Twilio API key matches upper- or lower-case hex, judged by the context of its own line', () => {
  const upperCaseKey = 'SK' + 'A3F9C27E5B1D4086F2E7C9B05D1A8E34';
  assert.equal(hasProviderCredential(`twilio ${upperCaseKey}`), true);
  assert.equal(checkSecrets('config.yaml', `TWILIO_API_KEY=${upperCaseKey}\n`).length, 1);
  const filler = ['a', 'b', 'c', 'd', 'e'].map((name) => `${name}: 1`);
  // A template literal that opens on line 1: the token is on line 7 with the Twilio word on line 6.
  const nearToken = ['const config = `', ...filler, 'twilio: true', `key: ${twilioKey}`, '`;'].join('\n');
  // Moving the word to the literal's first line leaves it six lines from the token.
  const nearLiteralStart = ['const config = `twilio: true', ...filler, `key: ${twilioKey}`, '`;'].join('\n');
  for (const [source, expected] of [
    [nearToken, 1],
    [nearLiteralStart, 0],
  ] as const) {
    assert.equal(sourceFindings(source).length, expected, source);
    assert.equal(checkSecrets('config.ts', source).length, expected, source);
  }
});

test('only a value that is wholly a provider token yields a visible marker', () => {
  assert.equal(providerTypeMarker('ghp_' + randomBody(36)), 'ghp_');
  assert.equal(providerTypeMarker('sk-proj-' + randomBody(64)), 'sk-proj-');
  assert.equal(providerTypeMarker('ghp_hunter2'), undefined);
  assert.equal(providerTypeMarker('AKIAplainpassword'), undefined);
  assert.equal(providerTypeMarker('hunter2hunter2'), undefined);
});
