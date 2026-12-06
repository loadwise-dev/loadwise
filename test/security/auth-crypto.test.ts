import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintBothWays, stubs } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

function summary(findings: Finding[], ruleId: string) {
  return findings
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]);
}

function lines(findings: Finding[], ruleId: string) {
  return summary(findings, ruleId).map(([line]) => line);
}

test('discarded-signature-verification-result flags only standalone synchronous Node crypto.verify calls', () => {
  const source = [
    "import { verify as verifyReceipt } from 'node:crypto';",
    "import * as crypto from 'crypto';",
    'declare const body: Uint8Array, key: string, signature: Uint8Array;',
    "verifyReceipt('sha256', body, key, signature);",
    '(crypto.verify(null, body, key, signature));',
    "const verified = verifyReceipt('sha256', body, key, signature);",
    "export const check = () => verifyReceipt('sha256', body, key, signature);",
    "verifyReceipt('sha256', body, key, signature, (_error, result) => use(result));",
    "if (verifyReceipt('sha256', body, key, signature)) use(true);",
    "function local(verifyReceipt: (...values: unknown[]) => boolean) { verifyReceipt('sha256', body, key, signature); }",
    "const chunkVerifier = crypto.createVerify('sha256');",
    'chunkVerifier.verify(key, signature);',
    "const verificationArguments = ['sha256', body, key, signature] as const;",
    'verifyReceipt(...verificationArguments);',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, {});
  for (const findings of [typed, untyped]) {
    assert.deepEqual(lines(findings, 'discarded-signature-verification-result'), [4, 5]);
  }
});

test('discarded-signature-verification-result requires the Node crypto module function', () => {
  const source = [
    "import defaultCrypto, { subtle } from 'node:crypto';",
    "import * as namespaceCrypto from 'crypto';",
    "const requiredCrypto = require('node:crypto');",
    "const { verify: requireVerify, subtle: requiredSubtle } = require('crypto');",
    'declare const body: Uint8Array, key: string, signature: Uint8Array, webKey: CryptoKey;',
    "subtle.verify('HMAC', webKey, signature, body);",
    "defaultCrypto.subtle.verify('HMAC', webKey, signature, body);",
    "namespaceCrypto.subtle.verify('HMAC', webKey, signature, body);",
    "requiredCrypto.subtle.verify('HMAC', webKey, signature, body);",
    "requiredSubtle.verify('HMAC', webKey, signature, body);",
    "require('node:crypto').subtle.verify('HMAC', webKey, signature, body);",
    "defaultCrypto.verify('sha256', body, key, signature);",
    "requiredCrypto.verify('sha256', body, key, signature);",
    "requireVerify('sha256', body, key, signature);",
    "require('crypto').verify('sha256', body, key, signature);",
    'function local(require: (id: string) => { verify(...args: unknown[]): Promise<boolean> }) {',
    "  require('crypto').verify('sha256', body, key, signature);",
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, {});
  for (const findings of [typed, untyped]) {
    assert.deepEqual(lines(findings, 'discarded-signature-verification-result'), [12, 13, 14, 15]);
  }
});

test('secret-compared-non-constant-time reports digests and secret-named values compared with request input', () => {
  const source = [
    "import express from 'express';",
    "import { createHmac, createHash } from 'node:crypto';",
    'const app = express();',
    "app.post('/hook', (req, res) => {",
    "  const expected = createHmac('sha256', process.env.HOOK_KEY!).update(req.body.raw).digest('hex');",
    "  if (expected !== req.headers['x-signature']) return res.send('no');",
    "  if (createHash('sha256').update('a').digest('hex') === req.query.hash) return res.send('hash');",
    '  const stored = { apiKey: process.env.API_KEY, resetToken: process.env.RESET };',
    "  if (req.headers['x-api-key'] === stored.apiKey) return res.send('key');",
    "  if (req.body.otp === stored.resetToken) return res.send('reset');",
    '});',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, stubs.express);
  assert.deepEqual(lines(typed, 'secret-compared-non-constant-time'), [6, 7, 9, 10]);
  assert.deepEqual(
    summary(untyped, 'secret-compared-non-constant-time'),
    summary(typed, 'secret-compared-non-constant-time'),
  );
});

test('secret-compared-non-constant-time ignores literals, enum members, untraced pairs, both-traced pairs and length reads', () => {
  const findings = lint(
    [
      "import express from 'express';",
      'const app = express();',
      'declare const stored: { token: string; password: string };',
      'declare const TokenKind: { Access: string };',
      "app.post('/login', (req, res) => {",
      "  if (req.body.password === '') return;",
      '  if (req.body.token === undefined) return;',
      '  if (req.body.token.length === stored.token.length) return;',
      '  if (req.body.password !== req.body.confirmPassword) return;',
      '  if (stored.password === stored.token) return;',
      '  if (req.body.kind === TokenKind.Access) return;',
      '  if (typeof req.body.token === "string") return;',
      '  res.send("ok");',
      '});',
    ].join('\n'),
    stubs.express,
  );
  assert.deepEqual(summary(findings, 'secret-compared-non-constant-time'), []);
});

test('secret-compared-non-constant-time is contextual for a bare token name', () => {
  const findings = lint(
    [
      "import express from 'express';",
      'const app = express();',
      'declare const device: { token: string };',
      "app.post('/device', (req, res) => { if (req.body.token !== device.token) res.send('changed'); });",
    ].join('\n'),
    stubs.express,
  );
  assert.deepEqual(summary(findings, 'secret-compared-non-constant-time'), [[4, true]]);
});

test('insecure-random-for-secret reports Math.random flowing into tokens, codes and secrets', () => {
  const source = [
    'export function make() {',
    '  const resetToken = Math.random().toString(36).slice(2);',
    '  const temp = Math.random().toString(36);',
    '  const session = { sessionKey: temp, expires: 1 };',
    '  const otp = Math.floor(100000 + Math.random() * 900000);',
    '  const code = `${Math.random()}`;',
    '  return { resetToken, session, otp, code, csrf: Math.random() };',
    '}',
    'export const generateInviteCode = () => Math.random().toString(16).substring(2, 10);',
    'export function newPin() { return Math.floor(Math.random() * 10000); }',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, 'insecure-random-for-secret'), [2, 3, 5, 7, 9, 10]);
  assert.deepEqual(summary(untyped, 'insecure-random-for-secret'), summary(typed, 'insecure-random-for-secret'));
});

test('random value flow survives type-only assertions and satisfies expressions', () => {
  const { typed, untyped } = lintBothWays(
    'export const resetToken = (<number>(Math.random() satisfies number)).toString(36);',
  );
  assert.deepEqual(lines(typed, 'insecure-random-for-secret'), [1]);
  assert.deepEqual(summary(untyped, 'insecure-random-for-secret'), summary(typed, 'insecure-random-for-secret'));
});

test('insecure-random-for-secret follows bracket access and const aliases of Math.random', () => {
  const source = [
    'const { random } = Math;',
    'const { random: rand } = Math;',
    'const pick = Math.random;',
    "export const resetToken = Math['random']().toString(36);",
    'export const sessionId = random().toString(36);',
    'export const apiKey = rand().toString(36);',
    'export const csrfToken = pick().toString(36);',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, 'insecure-random-for-secret'), [4, 5, 6, 7]);
  assert.deepEqual(summary(untyped, 'insecure-random-for-secret'), summary(typed, 'insecure-random-for-secret'));
});

test('insecure-random-for-secret is silent for a local Math or a non-const alias', () => {
  const findings = lint(
    [
      'let pick = Math.random;',
      'pick = () => 4;',
      'export function make() {',
      '  const Math = { random: () => 4 };',
      '  const token = Math.random().toString(36);',
      '  const secret = pick().toString(36);',
      '  return { token, secret };',
      '}',
      'export function rotate(random: () => number) { const resetToken = random(); return resetToken; }',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-random-for-secret'), []);
});

test('insecure-random-for-secret is contextual for plain identifiers and silent for non-secret names', () => {
  const findings = lint(
    [
      'declare const items: string[];',
      'export function make() {',
      '  const requestId = Math.random().toString(36).slice(2);',
      '  const retryDelay = Math.random() * 1000;',
      '  const color = Math.floor(Math.random() * 255);',
      '  const shipping = Math.random();',
      '  const mapping = Math.floor(Math.random() * 3);',
      '  const jitter = { tokenBucket: 1, jitterMs: Math.random() };',
      '  const pick = items[Math.floor(Math.random() * items.length)];',
      '  return { requestId, retryDelay, color, shipping, mapping, jitter, pick };',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-random-for-secret'), [[3, true]]);
});

test('weak-password-hash reports fast hashes of passwords and digests stored as passwords', () => {
  const source = [
    "import crypto from 'crypto';",
    "import CryptoJS from 'crypto-js';",
    "import md5 from 'md5';",
    'export function hashes(password: string, input: string) {',
    "  const a = crypto.createHash('md5').update(password).digest('hex');",
    "  const hashedPassword = crypto.createHash('sha256').update(input + 'salt').digest('hex');",
    '  const b = CryptoJS.SHA1(password).toString();',
    '  const c = md5(password);',
    "  return { a, hashedPassword, b, c, passwordHash: crypto.createHash('sha512').update(input).digest('hex') };",
    '}',
    'export function hashPassword(value: string) {',
    "  return crypto.createHash('sha1').update(value).digest('hex');",
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, 'weak-password-hash'), [5, 6, 7, 8, 9, 12]);
  assert.deepEqual(summary(untyped, 'weak-password-hash'), summary(typed, 'weak-password-hash'));
});

test('weak-password-hash is silent for cache keys, reset tokens, HMACs, bcrypt pre-hashes and constant-time comparisons', () => {
  const findings = lint(
    [
      "import crypto, { createHash, createHmac, timingSafeEqual } from 'crypto';",
      "import bcrypt from 'bcrypt';",
      'export async function others(password: string, url: string, email: string, resetToken: string, given: Buffer) {',
      "  const etag = crypto.createHash('md5').update(url).digest('hex');",
      "  const gravatar = createHash('md5').update(email.trim().toLowerCase()).digest('hex');",
      "  const passwordResetToken = createHash('sha256').update(resetToken).digest('hex');",
      "  const keyed = createHmac('sha256', 'k').update(password).digest('hex');",
      "  const stored = await bcrypt.hash(createHash('sha256').update(password).digest('base64'), 12);",
      "  const expected = createHash('sha256').update(password).digest();",
      '  timingSafeEqual(expected, given);',
      "  const strong = createHash('sha3-512').update(password).digest('hex');",
      '  return { etag, gravatar, passwordResetToken, keyed, stored, strong };',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'weak-password-hash'), []);
});

test('bcrypt-low-cost reports literal costs below 10, directly or through a const', () => {
  const source = [
    "import bcrypt from 'bcryptjs';",
    'const ROUNDS = 8;',
    'export async function hash(password: string) {',
    '  await bcrypt.hash(password, 4);',
    '  bcrypt.hashSync(password, ROUNDS);',
    '  await bcrypt.genSalt(9);',
    '  bcrypt.genSaltSync(1);',
    '  await bcrypt.hash(password, 10);',
    '  await bcrypt.hash(password, 12);',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, 'bcrypt-low-cost'), [4, 5, 6, 7]);
  assert.deepEqual(summary(untyped, 'bcrypt-low-cost'), summary(typed, 'bcrypt-low-cost'));
});

test('bcrypt-low-cost checks the non-test branch and ignores unknown costs and other libraries', () => {
  const findings = lint(
    [
      "import { hash } from 'bcrypt';",
      "import other from 'argon-like';",
      'declare const config: { rounds: number };',
      "const rounds = process.env.NODE_ENV === 'test' ? 4 : 12;",
      "const weakOutsideTest = process.env.NODE_ENV === 'test' ? 12 : 6;",
      'export async function run(password: string) {',
      '  await hash(password, rounds);',
      '  await hash(password, weakOutsideTest);',
      '  await hash(password, config.rounds);',
      '  await hash(password, 5 + 6);',
      "  await hash(password, 'a-salt-string');",
      '  await other.hash(password, 2);',
      "  if (process.env.NODE_ENV === 'test') await hash(password, 1);",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'bcrypt-low-cost'), [[8, false]]);
});

test('bcrypt-low-cost resolves rule options once per file analysis', () => {
  const source = "import { genSalt } from 'bcrypt';\nvoid genSalt(8);\nvoid genSalt(11);";
  const seen: string[] = [];
  const checkWithMinimum = (minCost?: number) =>
    lint(
      source,
      {},
      {
        projectDirectory: 'test/performance/virtual-project',
        ruleOptions(ruleId, relativeFile) {
          seen.push(`${ruleId}/${relativeFile}`);
          return minCost === undefined ? undefined : { minCost };
        },
      },
    );
  assert.deepEqual(lines(checkWithMinimum(12), 'bcrypt-low-cost'), [2, 3]);
  assert.deepEqual(lines(checkWithMinimum(), 'bcrypt-low-cost'), [2]);
  assert.deepEqual(seen, ['bcrypt-low-cost/main.ts', 'bcrypt-low-cost/main.ts']);
});

test('insecure-cipher reports createCipher, broken algorithms, ECB and fixed IVs', () => {
  const source = [
    "import crypto, { createCipheriv } from 'node:crypto';",
    "const iv = Buffer.from('0102030405060708', 'hex');",
    'export function run(key: Buffer, secret: string) {',
    '  crypto.createCipher("aes192", secret);',
    '  crypto.createDecipher("aes192", secret);',
    '  createCipheriv("des-ede3-cbc", key, crypto.randomBytes(8));',
    '  createCipheriv("aes-128-ecb", key, null);',
    '  createCipheriv("aes-256-cbc", key, Buffer.alloc(16, 0));',
    '  createCipheriv("aes-256-cbc", key, iv);',
    '  createCipheriv("aes-256-cbc", key, "0123456789abcdef");',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, 'insecure-cipher'), [4, 5, 6, 7, 8, 9, 10]);
  assert.deepEqual(summary(untyped, 'insecure-cipher'), summary(typed, 'insecure-cipher'));
  const messages = typed
    .filter((finding: Finding) => finding.ruleId === 'insecure-cipher')
    .map((finding: Finding) => finding.message);
  assert.match(messages[3], /ECB mode/);
  assert.match(messages[4], /fixed IV/);
});

test('insecure-cipher is silent for authenticated modes with random IVs', () => {
  const findings = lint(
    [
      "import { createCipheriv, createDecipheriv, randomBytes } from 'crypto';",
      'export function run(key: Buffer, stored: Buffer) {',
      "  createCipheriv('aes-256-gcm', key, randomBytes(12));",
      "  createCipheriv('aes-256-cbc', key, randomBytes(16));",
      "  createDecipheriv('aes-256-gcm', key, stored.subarray(0, 12));",
      "  createCipheriv('chacha20-poly1305', key, Buffer.from(process.env.NONCE ?? '', 'hex'));",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-cipher'), []);
});

test('tls-verification-disabled reports literal overrides and demotes non-production guards', () => {
  const source = [
    "import https from 'node:https';",
    'declare const isDev: boolean;',
    'export const agent = new https.Agent({ rejectUnauthorized: false });',
    'export const options = { strictSSL: false, "rejectUnauthorized": false };',
    "process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';",
    "process.env['NODE_TLS_REJECT_UNAUTHORIZED'] = '0';",
    "if (process.env.NODE_ENV !== 'production') { process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0'; }",
    'export const flagged = isDev ? { rejectUnauthorized: false } : {};',
  ].join('\n');
  assert.deepEqual(summary(lint(source), 'tls-verification-disabled'), [
    [3, false],
    [4, false],
    [4, false],
    [5, false],
    [6, false],
    [7, true],
    [8, true],
  ]);
});

test('tls-verification-disabled is silent for verification on, expressions and unrelated variables', () => {
  const findings = lint(
    [
      'declare const allow: boolean;',
      'export const a = { rejectUnauthorized: true };',
      'export const b = { rejectUnauthorized: allow };',
      'export const c = { rejectUnauthorized: !allow };',
      "process.env.NODE_TLS_REJECT_UNAUTHORIZED = '1';",
      "process.env.OTHER_SETTING = '0';",
      'export const d = { strictSSL: true, ssl: false };',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'tls-verification-disabled'), []);
});

test('tls-verification-disabled follows the effective option across local object spreads', () => {
  const source = [
    'declare const extra: object;',
    'const base = { rejectUnauthorized: false };',
    'const strict = { strictSSL: false } as const;',
    'const uncertain = { rejectUnauthorized: false };',
    'export const shared = { rejectUnauthorized: false };',
    'export const first = { ...base, rejectUnauthorized: true };',
    "export const second = { ...base, ['rejectUnauthorized']: true };",
    'export const third = { ...strict, strictSSL: true };',
    'export const fourth = { ...uncertain, rejectUnauthorized: true, ...extra };',
    'export const fifth = { ...shared, rejectUnauthorized: true };',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [4, 5]);
});

test('tls-verification-disabled reports a Node HTTPS agent that discards the hostname verifier result', () => {
  const source = [
    "import { Agent as HttpsAgent } from 'node:https';",
    "import { checkServerIdentity as checkHostname } from 'node:tls';",
    "import * as tls from 'tls';",
    'new HttpsAgent({ checkServerIdentity(host, cert) { checkHostname(host, cert); } });',
    'new HttpsAgent({ checkServerIdentity: (host, cert) => { tls.checkServerIdentity(host, cert); return; } });',
    'new HttpsAgent({ checkServerIdentity: checkHostname });',
    'new HttpsAgent({ checkServerIdentity: (host, cert) => checkHostname(host, cert) });',
    'new HttpsAgent({ checkServerIdentity(host, cert) { const error = checkHostname(host, cert); if (error) throw error; } });',
    'new HttpsAgent({ checkServerIdentity(host, cert) { const checkHostname = verifyManually; checkHostname(host, cert); } });',
    'new HttpsAgent({ checkServerIdentity(host, cert) { checkHostname(host, cert); }, ...externalOptions });',
    'new OtherAgent({ checkServerIdentity(host, cert) { checkHostname(host, cert); } });',
    "if (process.env.NODE_ENV === 'development') new HttpsAgent({ checkServerIdentity(host, cert) { checkHostname(host, cert); } });",
    "new HttpsAgent({ get checkServerIdentity() { checkHostname('example.test', fixtureCertificate); } });",
  ].join('\n');
  const findings = lint(source);
  assert.deepEqual(summary(findings, 'tls-verification-disabled'), [
    [4, false],
    [5, false],
    [12, true],
  ]);
  const verifierFindings = findings.filter(({ ruleId }) => ruleId === 'tls-verification-disabled');
  assert.ok(verifierFindings.every(({ message }) => message.includes('hostname verification')));
});

test('tls-verification-disabled keeps caller-controlled options contextual', () => {
  const source = [
    'export function buildOptions(params: { ignoreHTTPSErrors?: boolean }) {',
    '  return params.ignoreHTTPSErrors ? { rejectUnauthorized: false } : {};',
    '}',
    'export function otherOptions(enabled: boolean) {',
    '  return enabled ? { rejectUnauthorized: false } : {};',
    '}',
  ].join('\n');
  assert.deepEqual(summary(lint(source), 'tls-verification-disabled'), [
    [2, true],
    [5, false],
  ]);
});

test('tls-verification-disabled requires the caller option to select the reported branch', () => {
  const source = [
    'export function options(insecure: boolean, rejectUnauthorized?: boolean, unrelated = false) {',
    '  const positive = insecure ? { strictSSL: false } : {};',
    '  const opposite = insecure ? {} : { strictSSL: false };',
    '  const negated = !insecure ? {} : { strictSSL: false };',
    '  const strict = rejectUnauthorized === false ? { strictSSL: false } : {};',
    '  const omitted = !rejectUnauthorized ? { strictSSL: false } : {};',
    '  const ambiguous = insecure || unrelated ? { strictSSL: false } : {};',
    '  const both = insecure && unrelated ? { strictSSL: false } : {};',
    '  return [positive, opposite, negated, strict, omitted, ambiguous, both];',
    '}',
    'export function locals(settings: { ignoreHTTPSErrors?: boolean }) {',
    '  const ignoreHTTPSErrors = true;',
    '  const localOptions = { ignoreHTTPSErrors: true };',
    '  const direct = ignoreHTTPSErrors ? { strictSSL: false } : {};',
    '  const member = localOptions.ignoreHTTPSErrors ? { strictSSL: false } : {};',
    '  const parameter = settings["ignoreHTTPSErrors"] === true ? { strictSSL: false } : {};',
    '  return [direct, member, parameter];',
    '}',
    'export function reassigned(insecure: boolean, settings: { ignoreHTTPSErrors?: boolean }) {',
    '  insecure = true;',
    '  settings.ignoreHTTPSErrors = true;',
    '  const direct = insecure ? { strictSSL: false } : {};',
    '  const member = settings.ignoreHTTPSErrors ? { strictSSL: false } : {};',
    '  return [direct, member];',
    '}',
  ].join('\n');
  assert.deepEqual(summary(lint(source), 'tls-verification-disabled'), [
    [2, true],
    [3, false],
    [4, true],
    [5, true],
    [6, false],
    [7, false],
    [8, true],
    [14, false],
    [15, false],
    [16, true],
    [22, false],
    [23, false],
  ]);
});

test('tls-verification-disabled keeps the default diagnostic when caller options are aliased', () => {
  const source = [
    'type Settings = { ignoreHTTPSErrors?: boolean; retries?: number };',
    'export function aliased(settings: Settings) {',
    '  const internal = settings;',
    '  internal.ignoreHTTPSErrors = true;',
    '  return settings.ignoreHTTPSErrors ? { strictSSL: false } : {};',
    '}',
    'export function direct(settings: Settings) {',
    '  settings.retries = 1;',
    '  return settings.ignoreHTTPSErrors && settings.retries ? { strictSSL: false } : {};',
    '}',
  ].join('\n');
  assert.deepEqual(summary(lint(source), 'tls-verification-disabled'), [
    [5, false],
    [9, true],
  ]);
});

test('tls-verification-disabled keeps caller options contextual across read-only helper calls', () => {
  const source = [
    'type RequestOptions = { url?: string; rejectUnauthorized?: boolean; agentOptions?: Record<string, unknown> };',
    'declare function externalHelper(opts: RequestOptions): string;',
    'const getHost = (opts: RequestOptions) => opts.url ?? "";',
    'function mutateOption(opts: RequestOptions) { opts.rejectUnauthorized = Boolean(opts.url); }',
    'function deleteOption(opts: RequestOptions) { delete opts.rejectUnauthorized; }',
    'function aliasOption(opts: RequestOptions) { const copy = opts; return copy.url; }',
    'export function readOnlyHelper(requestObject: RequestOptions) {',
    '  const host = getHost(requestObject);',
    '  const agentOptions: Record<string, unknown> = { ...requestObject.agentOptions, host };',
    '  if (requestObject.rejectUnauthorized === false) {',
    '    agentOptions.rejectUnauthorized = false;',
    '  }',
    '  return agentOptions;',
    '}',
    'export function mutatingHelper(requestObject: RequestOptions) {',
    '  mutateOption(requestObject);',
    '  if (requestObject.rejectUnauthorized === false) return { rejectUnauthorized: false };',
    '  return {};',
    '}',
    'export function deletingHelper(requestObject: RequestOptions) {',
    '  deleteOption(requestObject);',
    '  if (requestObject.rejectUnauthorized === false) return { rejectUnauthorized: false };',
    '  return {};',
    '}',
    'export function aliasingHelper(requestObject: RequestOptions) {',
    '  aliasOption(requestObject);',
    '  if (requestObject.rejectUnauthorized === false) return { rejectUnauthorized: false };',
    '  return {};',
    '}',
    'export function opaqueHelper(requestObject: RequestOptions) {',
    '  externalHelper(requestObject);',
    '  if (requestObject.rejectUnauthorized === false) return { rejectUnauthorized: false };',
    '  return {};',
    '}',
    'let reassignedHelper = (opts: RequestOptions) => opts.url;',
    'reassignedHelper = (opts: RequestOptions) => { opts.rejectUnauthorized = false; return opts.url; };',
    'export function reassignedHelperCaller(requestObject: RequestOptions) {',
    '  reassignedHelper(requestObject);',
    '  if (requestObject.rejectUnauthorized === false) return { rejectUnauthorized: false };',
    '  return {};',
    '}',
    'function argumentsMutator(opts: RequestOptions) { arguments[0].rejectUnauthorized = false; return opts.url; }',
    'export function argumentsHelperCaller(requestObject: RequestOptions) {',
    '  argumentsMutator(requestObject);',
    '  if (requestObject.rejectUnauthorized === false) return { rejectUnauthorized: false };',
    '  return {};',
    '}',
  ].join('\n');
  assert.deepEqual(summary(lint(source), 'tls-verification-disabled'), [
    [11, true],
    [17, false],
    [22, false],
    [27, false],
    [32, false],
    [36, false],
    [39, false],
    [42, false],
    [45, false],
  ]);
});

test('tls-verification-disabled reports a constant false once, where it is set', () => {
  const source = [
    'declare function connect(options: object): void;',
    'const DISABLED = false;',
    'const ENABLED = true;',
    'const first = { rejectUnauthorized: false };',
    'connect({ ...first, rejectUnauthorized: DISABLED });',
    'const second = { rejectUnauthorized: DISABLED };',
    'connect({ ...second, rejectUnauthorized: true });',
    'connect({ strictSSL: DISABLED });',
    'const third = { rejectUnauthorized: false };',
    'const rejectUnauthorized = ENABLED;',
    'connect({ ...third, rejectUnauthorized });',
    'connect({ rejectUnauthorized: ENABLED });',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [5, 8]);
});

test('tls-verification-disabled reports a shorthand that holds a constant false', () => {
  const source = [
    'declare const unknown: { rejectUnauthorized: boolean };',
    'const base = { rejectUnauthorized: false };',
    'export function disabled() {',
    '  const rejectUnauthorized = false;',
    '  return { ...base, rejectUnauthorized };',
    '}',
    'export function enabled() {',
    '  const rejectUnauthorized = true;',
    '  return { rejectUnauthorized };',
    '}',
    'export function runtime() {',
    '  const { rejectUnauthorized } = unknown;',
    '  return { rejectUnauthorized };',
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [5]);
});

test('tls-verification-disabled reports one finding for mysql2 with verification off', () => {
  const source = [
    "import mysql from 'mysql2';",
    'const DISABLED = false;',
    'const rejectUnauthorized = false;',
    'mysql.createPool({ ssl: { rejectUnauthorized: DISABLED, verifyIdentity: false } });',
    'mysql.createPool({ ssl: { rejectUnauthorized, verifyIdentity: false } });',
    'mysql.createPool({ ssl: { rejectUnauthorized: true, verifyIdentity: false } });',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [4, 5, 6]);
});

test('tls-verification-disabled is quiet when a later setting in the object turns verification on', () => {
  const source = [
    'declare function connect(options: object): void;',
    'declare const extra: object;',
    'declare const verify: boolean;',
    'const DISABLED = false;',
    'connect({ rejectUnauthorized: DISABLED, ...{ rejectUnauthorized: true } });',
    'connect({ rejectUnauthorized: false, rejectUnauthorized: true });',
    'connect({ rejectUnauthorized: DISABLED, ...{ rejectUnauthorized: false } });',
    'connect({ rejectUnauthorized: DISABLED, ...extra });',
    'connect({ rejectUnauthorized: DISABLED, ...{ rejectUnauthorized: verify } });',
    'connect({ rejectUnauthorized: true, ...{ strictSSL: true }, strictSSL: DISABLED });',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [7, 7, 8, 9, 10]);
});

test('tls-verification-disabled keeps a spread setting that a computed false key replaces', () => {
  const source = [
    'declare function connect(options: object): void;',
    "connect({ ...{ rejectUnauthorized: false }, ['rejectUnauthorized']: false });",
    "connect({ ...{ rejectUnauthorized: false }, ['rejectUnauthorized']: true });",
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [2]);
});

test('tls-verification-disabled ignores a spread literal whose setting an enclosing object replaces', () => {
  const source = [
    'declare function connect(options: object): void;',
    'declare const extra: object;',
    'const DISABLED = false;',
    'connect({ ...{ rejectUnauthorized: DISABLED }, rejectUnauthorized: true });',
    'connect({ ...{ rejectUnauthorized: false }, rejectUnauthorized: true });',
    'connect({ ...({ ...{ strictSSL: false } } as const), strictSSL: true });',
    'connect({ ...{ rejectUnauthorized: false }, ...{ rejectUnauthorized: true } });',
    'connect({ ...{ rejectUnauthorized: DISABLED }, rejectUnauthorized: false });',
    'connect({ ...{ rejectUnauthorized: false }, ...extra });',
    'connect({ rejectUnauthorized: true, ...{ rejectUnauthorized: DISABLED } });',
    'connect({ ...{ rejectUnauthorized: false }, strictSSL: true });',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [8, 9, 10, 11]);
});

test('tls-verification-disabled keeps a spread false whose replacement may leave verification off', () => {
  const source = [
    'declare function connect(options: object): void;',
    'declare const flag: boolean;',
    'connect({ ...{ rejectUnauthorized: false }, get rejectUnauthorized() { return false; } });',
    'connect({ ...{ rejectUnauthorized: false }, rejectUnauthorized: !1 });',
    'connect({ ...{ rejectUnauthorized: false }, rejectUnauthorized: flag ? false : false });',
    'connect({ ...{ rejectUnauthorized: false }, rejectUnauthorized: flag });',
    'connect({ ...{ ...{ strictSSL: false }, strictSSL: flag } });',
    'connect({ ...{ rejectUnauthorized: false }, set rejectUnauthorized(value: boolean) {} });',
    'connect({ ...{ rejectUnauthorized: false }, rejectUnauthorized: undefined });',
    'connect({ ...{ rejectUnauthorized: false }, rejectUnauthorized: void 0 });',
    'connect({ ...{ ...{ strictSSL: false }, strictSSL: flag }, strictSSL: true });',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'tls-verification-disabled'), [3, 4, 5, 6, 7]);
});

test('insecure-cipher allows RFC 3394 default IV for AES key wrap and still flags other static IVs', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'const rfcIv = Buffer.alloc(8, 0xa6);',
    "const hexIv = Buffer.from('a6a6a6a6a6a6a6a6', 'hex');",
    'const arrIv = Buffer.from([0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6]);',
    'const customIv = Buffer.alloc(8, 0);',
    "export const wrap1 = crypto.createCipheriv('id-aes256-wrap', Buffer.alloc(32), rfcIv);",
    "export const wrap2 = crypto.createCipheriv('aes128-wrap', Buffer.alloc(16), hexIv);",
    "export const wrap3 = crypto.createCipheriv('id-aes192-wrap', Buffer.alloc(24), arrIv);",
    "export const badWrap = crypto.createCipheriv('id-aes256-wrap', Buffer.alloc(32), customIv);",
    "export const badGcm = crypto.createCipheriv('aes-256-gcm', Buffer.alloc(32), rfcIv);",
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'insecure-cipher'), [9, 10]);
});

test('tls-verification-disabled suppresses servers without requestCert and tailors mTLS server guidance', () => {
  const source = [
    "import tls from 'node:tls';",
    "import https from 'node:https';",
    'const noCertOpts = { requestCert: false, rejectUnauthorized: false };',
    'export const tlsNoCert = tls.createServer({ requestCert: false, rejectUnauthorized: false });',
    'export const tlsOmittedCert = tls.createServer({ rejectUnauthorized: false });',
    'export const tlsConstNoCert = tls.createServer(noCertOpts);',
    'export const httpsMtls = https.createServer({ requestCert: true, rejectUnauthorized: false });',
    'export const tlsClient = tls.connect({ rejectUnauthorized: false });',
  ].join('\n');
  const findings = lint(source).filter((finding) => finding.ruleId === 'tls-verification-disabled');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 8],
  );
  assert.match(findings[0]?.message ?? '', /client certificates/i);
  assert.match(findings[1]?.message ?? '', /server certificate/i);
});
