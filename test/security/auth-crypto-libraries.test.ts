import { test } from 'node:test';
import assert from 'node:assert/strict';
import ts from 'typescript';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { lint, lintBothWays } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

function summary(findings: Finding[], ruleId: string) {
  return findings
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]);
}

function lines(findings: Finding[], ruleId: string) {
  return summary(findings, ruleId).map(([line]) => line);
}

function assertBothWays(source: string, ruleId: string, expected: number[]) {
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, ruleId), expected);
  assert.deepEqual(summary(untyped, ruleId), summary(typed, ruleId));
}

test('insecure-cipher reports crypto-js DES, TripleDES, RC4 and Blowfish helpers and ECB mode', () => {
  const source = [
    "import CryptoJS from 'crypto-js';",
    "import { TripleDES, mode } from 'crypto-js';",
    "import RC4 from 'crypto-js/rc4';",
    'export function seal(message: string, key: string) {',
    '  CryptoJS.DES.encrypt(message, key);',
    '  TripleDES.decrypt(message, key);',
    '  RC4.encrypt(message, key);',
    "  CryptoJS['Blowfish'].encrypt(message, key);",
    '  CryptoJS.AES.encrypt(message, key, {',
    '    mode: CryptoJS.mode.ECB,',
    '  });',
    '  return CryptoJS.AES.encrypt(message, key, { mode: mode.ECB }).toString();',
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [5, 6, 7, 8, 10, 12]);
});

test('insecure-cipher is silent for crypto-js AES in CBC or CTR mode and for unrelated encrypt calls', () => {
  const findings = lint(
    [
      "import CryptoJS from 'crypto-js';",
      'declare const vault: { DES: { encrypt(message: string, key: string): string } };',
      'export function seal(message: string, key: string, iv: CryptoJS.lib.WordArray) {',
      '  CryptoJS.AES.encrypt(message, key);',
      '  CryptoJS.AES.encrypt(message, key, { iv, mode: CryptoJS.mode.CTR });',
      '  CryptoJS.Rabbit.encrypt(message, key);',
      '  vault.DES.encrypt(message, key);',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-cipher'), []);
});

test('insecure-cipher reports node-forge DES, 3DES and AES-ECB on the algorithm argument', () => {
  const source = [
    "import forge from 'node-forge';",
    "import { cipher } from 'node-forge';",
    "const algorithm = 'AES-ECB';",
    'export function seal(key: string) {',
    "  forge.cipher.createCipher('DES-CBC', key);",
    "  cipher.createDecipher('3DES-ECB', key);",
    '  forge.cipher.createCipher(algorithm, key);',
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [5, 6, 7]);
  const messages = lint(source)
    .filter((finding: Finding) => finding.ruleId === 'insecure-cipher')
    .map((finding: Finding) => finding.message);
  assert.match(messages[0], /DES-CBC is a broken or outdated cipher/);
  assert.match(messages[2], /ECB mode/);
});

test('insecure-cipher is silent for node-forge AES-GCM and AES-CBC', () => {
  const findings = lint(
    [
      "import forge from 'node-forge';",
      'export function seal(key: string) {',
      "  forge.cipher.createCipher('AES-GCM', key);",
      "  forge.cipher.createCipher('AES-CBC', key);",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-cipher'), []);
});

test('insecure-cipher reports a fixed IV or counter passed to WebCrypto subtle.encrypt', () => {
  const source = [
    "import { webcrypto } from 'node:crypto';",
    'const zeroIv = new Uint8Array(12);',
    "const textIv = new TextEncoder().encode('static-nonce');",
    'export async function seal(key: CryptoKey, data: Uint8Array) {',
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: zeroIv }, key, data);",
    "  await globalThis.crypto.subtle.encrypt({ name: 'AES-CBC', iv: textIv }, key, data);",
    "  await webcrypto.subtle.encrypt({ name: 'AES-CTR', counter: new Uint8Array(16), length: 64 }, key, data);",
    '  const subtle = crypto.subtle;',
    "  return subtle.encrypt({ name: 'aes-gcm', iv: new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]) }, key, data);",
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [5, 6, 7, 9]);
});

test('insecure-cipher is silent for random WebCrypto IVs, buffers filled later and decryption', () => {
  const findings = lint(
    [
      'export async function seal(key: CryptoKey, data: Uint8Array, stored: Uint8Array) {',
      '  const iv = new Uint8Array(12);',
      '  crypto.getRandomValues(iv);',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, data);",
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: crypto.getRandomValues(new Uint8Array(12)) }, key, data);",
      "  await crypto.subtle.decrypt({ name: 'AES-GCM', iv: new Uint8Array(12) }, key, stored);",
      "  await crypto.subtle.encrypt({ name: 'RSA-OAEP' }, key, data);",
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12, crypto.getRandomValues(new Uint8Array(12))) }, key, data);",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-cipher'), []);
});

test('tls-verification-disabled reports MongoDB options and connection strings that skip verification', () => {
  const source = [
    "import { MongoClient } from 'mongodb';",
    "import mongoose from 'mongoose';",
    'declare const host: string;',
    "export const client = new MongoClient('mongodb://db:27017', {",
    '  tls: true,',
    '  tlsAllowInvalidCertificates: true,',
    '});',
    "mongoose.connect('mongodb://db:27017/app', { tlsAllowInvalidHostnames: true, sslValidate: false });",
    "export const insecure = new MongoClient('mongodb+srv://cluster.example.net/app?tls=true&tlsInsecure=true');",
    'export const templated = new MongoClient(`mongodb://${host}:27017/app?tlsAllowInvalidCertificates=TRUE`);',
    'declare const isDevelopment: boolean;',
    "export const local = new MongoClient('mongodb://db:27017', { tlsInsecure: isDevelopment });",
    "if (process.env.NODE_ENV !== 'production') mongoose.connect('mongodb://db', { tlsInsecure: true });",
  ].join('\n');
  assert.deepEqual(summary(lint(source), 'tls-verification-disabled'), [
    [6, false],
    [8, false],
    [8, false],
    [9, false],
    [10, false],
    [13, true],
  ]);
});

test('tls-verification-disabled is silent for verified MongoDB connections', () => {
  const findings = lint(
    [
      "import { MongoClient } from 'mongodb';",
      'export const client = new MongoClient(',
      "  'mongodb://db:27017/app?tls=true&tlsAllowInvalidCertificates=false&tlsCAFile=/etc/ca.pem',",
      '  { tlsAllowInvalidCertificates: false, tlsAllowInvalidHostnames: true, tlsInsecure: false, sslValidate: true, ...{ tlsAllowInvalidHostnames: false } },',
      ');',
      "export const docs = 'https://example.com/?tlsInsecure=true';",
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'tls-verification-disabled'), []);
  // `sslValidate` is reported only in a file that uses MongoDB.
  assert.deepEqual(summary(lint('export const other = { sslValidate: false };'), 'tls-verification-disabled'), []);
});

test('insecure-random-for-secret reports nanoid/non-secure and shortid output used as a secret', () => {
  const source = [
    "import { nanoid, customAlphabet } from 'nanoid/non-secure';",
    "import shortid from 'shortid';",
    "const makeCode = customAlphabet('0123456789', 6);",
    'export function issue() {',
    '  const resetToken = nanoid();',
    '  const inviteCode = makeCode();',
    '  const apiKey = shortid.generate();',
    '  return { resetToken, inviteCode, apiKey, sessionSecret: shortid() };',
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-random-for-secret', [5, 6, 7, 8]);
});

test('insecure-random-for-secret is silent for nanoid/non-secure and shortid ids and for secure nanoid', () => {
  const findings = lint(
    [
      "import { nanoid as fastId } from 'nanoid/non-secure';",
      "import { nanoid } from 'nanoid';",
      "import shortid from 'shortid';",
      'export function issue() {',
      '  const orderId = fastId();',
      '  const slug = shortid.generate();',
      '  const resetToken = nanoid();',
      '  return { orderId, slug, resetToken, valid: shortid.isValid(slug) };',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-random-for-secret'), []);
});

test('insecure-cipher follows the effective IV, mode and algorithm object after overrides and aliases', () => {
  const findings = lint(
    [
      "import CryptoJS from 'crypto-js';",
      'export async function seal(key: CryptoKey, data: Uint8Array, message: string, secret: string) {',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(12), ...{ iv: crypto.getRandomValues(new Uint8Array(12)) } }, key, data);",
      '  CryptoJS.AES.encrypt(message, secret, { mode: CryptoJS.mode.ECB, ...{ mode: CryptoJS.mode.CTR } });',
      '  const iv = new Uint8Array(12);',
      '  const alias = iv;',
      '  crypto.getRandomValues(alias);',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, data);",
      "  const algorithm = { name: 'AES-GCM', iv: new Uint8Array(12) };",
      '  algorithm.iv = crypto.getRandomValues(new Uint8Array(12));',
      '  await crypto.subtle.encrypt(algorithm, key, data);',
      "  const fixed = { name: 'AES-GCM', iv: new Uint8Array(12) };",
      '  await crypto.subtle.encrypt(fixed, key, data);',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'insecure-cipher'), [12]);
});

test('tls-verification-disabled follows enclosing spreads and parses MongoDB query parameters', () => {
  const findings = lint(
    [
      "import { MongoClient } from 'mongodb';",
      'declare const uri: string;',
      'export const replaced = new MongoClient(uri, { ...{ tlsInsecure: true }, tlsInsecure: false });',
      "export const named = new MongoClient('mongodb://db/app?tls=true&appName=worker?tlsInsecure=true');",
      "export const insecure = new MongoClient('mongodb://db/app?appName=worker&tlsInsecure=true');",
      "export const kept = new MongoClient(uri, { ...{ tlsInsecure: true }, appName: 'worker' });",
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'tls-verification-disabled'), [5, 6]);
});

test('insecure-random-for-secret ignores a predictable value used only as a conditional test', () => {
  const findings = lint(
    [
      "import { nanoid } from 'nanoid/non-secure';",
      'export const token = nanoid() ? crypto.randomUUID() : crypto.randomUUID();',
      'export const session = Math.random() > 0.5 ? crypto.randomUUID() : crypto.randomUUID();',
      'export const resetToken = Math.random() > 0.5 ? nanoid() : crypto.randomUUID();',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'insecure-random-for-secret'), [4]);
});

test('mutated crypto-js options and MongoDB bases overridden at every use stay quiet', () => {
  const findings = lint(
    [
      "import CryptoJS from 'crypto-js';",
      "import { MongoClient } from 'mongodb';",
      'declare const uri: string;',
      'export function seal(message: string, key: string) {',
      '  const options = { mode: CryptoJS.mode.ECB };',
      '  options.mode = CryptoJS.mode.CTR;',
      '  return CryptoJS.AES.encrypt(message, key, options);',
      '}',
      'const base = { tlsInsecure: true };',
      'export const client = new MongoClient(uri, { ...base, tlsInsecure: false });',
      'const leaky = { tlsInsecure: true };',
      'export const other = new MongoClient(uri, { ...leaky });',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'insecure-cipher'), []);
  assert.deepEqual(lines(findings, 'tls-verification-disabled'), [11]);
});

test('MongoDB option overrides require an object whose ownership is local to the client', () => {
  const source =
    "import { MongoClient } from 'mongodb'; new MongoClient('mongodb://db/app?tlsInsecure=true', options);";
  const options = 'const options = { tlsInsecure: false };';
  assert.deepEqual(lines(lint(options + source), 'tls-verification-disabled'), []);
  const shared = withProgram(source, { 'options.ts': options }, analyzeFile, {
    moduleDetection: ts.ModuleDetectionKind.Legacy,
  });
  assert.deepEqual(lines(shared, 'tls-verification-disabled'), [1]);
});

test('a MongoDB connection-string option overridden by the client options stays quiet', () => {
  const findings = lint(
    [
      "import { MongoClient } from 'mongodb';",
      "export const safe = new MongoClient('mongodb://db/app?tlsInsecure=true', { tlsInsecure: false });",
      "export const unsafe = new MongoClient('mongodb://db/app?tlsInsecure=true', { appName: 'worker' });",
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'tls-verification-disabled'), [3]);
});
