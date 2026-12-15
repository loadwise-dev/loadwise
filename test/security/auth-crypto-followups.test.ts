// Follow-ups to the crypto, TLS and password-hash coverage: shorthand and `let` values, order-aware
// changes, MongoDB option forms and generator aliases.
import { test } from 'node:test';
import assert from 'node:assert/strict';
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

function messages(findings: Finding[], ruleId: string) {
  return findings.filter((finding: Finding) => finding.ruleId === ruleId).map((finding: Finding) => finding.message);
}

function assertBothWays(source: string, ruleId: string, expected: number[]) {
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(typed, ruleId), expected);
  assert.deepEqual(summary(untyped, ruleId), summary(typed, ruleId));
}

test('shorthand work-factor options resolve to their const values', () => {
  const source = [
    "import argon2 from 'argon2';",
    "import { hash } from '@node-rs/bcrypt';",
    "import crypto from 'node:crypto';",
    'const memoryCost = 4096;',
    'const cost = 8;',
    'const N = 1024;',
    'export async function store(password: string, salt: string) {',
    '  await argon2.hash(password, { memoryCost, timeCost: 3 });',
    '  crypto.scryptSync(password, salt, 64, { N });',
    '  await hash(password, { cost });',
    '}',
  ].join('\n');
  assertBothWays(source, 'weak-password-hash', [8, 9]);
  assertBothWays(source, 'bcrypt-low-cost', [10]);
});

test('shorthand work factors at the minimum or from a reassignable variable stay quiet', () => {
  const findings = lint(
    [
      "import argon2 from 'argon2';",
      "import { hash } from '@node-rs/bcrypt';",
      'const memoryCost = 65536;',
      'let cost = 8;',
      'export async function store(password: string, next: number) {',
      '  cost = next;',
      '  await argon2.hash(password, { memoryCost, timeCost: 3 });',
      '  await hash(password, { cost });',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'weak-password-hash'), []);
  assert.deepEqual(lines(findings, 'bcrypt-low-cost'), []);
});

test('the TLS option message names MongoDB only in a file that uses it', () => {
  const generic = messages(lint('export const settings = { tlsInsecure: true };'), 'tls-verification-disabled');
  assert.equal(generic.length, 1);
  assert.doesNotMatch(generic[0], /MongoDB/);
  const mongo = messages(
    lint(
      [
        "import { MongoClient } from 'mongodb';",
        "export const client = new MongoClient('mongodb://db', { tlsInsecure: true });",
      ].join('\n'),
    ),
    'tls-verification-disabled',
  );
  assert.match(mongo[0], /The MongoDB option `tlsInsecure`/);
});

test('only statically safe MongoDB overrides silence an insecure option', () => {
  const findings = lint(
    [
      "import { MongoClient } from 'mongodb';",
      'declare const flags: { tlsInsecure: boolean };',
      'declare const extra: object;',
      'declare const uri: string;',
      'const safeOptions = { tlsInsecure: false };',
      "export const a = new MongoClient('mongodb://db/app?tlsInsecure=true', safeOptions);",
      "export const b = new MongoClient('mongodb://db/app?tlsInsecure=true', { tlsInsecure: flags.tlsInsecure });",
      "export const c = new MongoClient('mongodb://db/app?tlsInsecure=true', { ...extra });",
      'export const d = new MongoClient(uri, { ...{ tlsInsecure: true }, ...extra });',
      'export const e = new MongoClient(uri, { ...{ tlsInsecure: true }, tlsInsecure: flags.tlsInsecure });',
      'export const f = new MongoClient(uri, { ...{ tlsInsecure: true }, tlsInsecure: false });',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'tls-verification-disabled'), [7, 8, 9, 10]);
});

test('MongoDB connection strings: uppercase scheme, percent-encoding and literal interpolations', () => {
  const findings = lint(
    [
      'declare const host: string;',
      "export const upper = 'MONGODB://db/app?tlsInsecure=true';",
      "export const encoded = 'mongodb://db/app?tls%49nsecure=%74rue';",
      'export const interpolated = `mongodb://${host}/app?tlsInsecure=${true}`;',
      'export const unknown = `mongodb://${host}/app?tlsInsecure=${host}`;',
      "export const malformed = 'mongodb://db/app?tlsInsecure=%E0%A4%A';",
      "export const off = 'mongodb://db/app?tlsInsecure=%66alse';",
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'tls-verification-disabled'), [2, 3, 4]);
  const upperOnly = lint("export const upper = 'MONGODB://db/app?tlsInsecure=true';");
  assert.deepEqual(lines(upperOnly, 'tls-verification-disabled'), [1]);
});

test('MongoDB TLS URI parameters preserve their entire value before decoding', () => {
  const source = [
    "export const rawSeparator = 'mongodb://fixture.invalid/?tlsInsecure=true=fixture';",
    "export const encodedSeparator = 'mongodb://fixture.invalid/?tlsInsecure=true%3Dfixture';",
    "export const trueValue = 'mongodb://fixture.invalid/?tlsInsecure=true';",
    "export const missingValue = 'mongodb://fixture.invalid/?tlsInsecure';",
  ].join('\n');
  assertBothWays(source, 'tls-verification-disabled', [3]);
});

test('a named MongoDB TLS option spread requires a known override', () => {
  const source = [
    "import { MongoClient } from 'mongodb';",
    'declare const verify: boolean;',
    'const unknown = { tlsInsecure: true };',
    'const safe = { tlsInsecure: true };',
    "new MongoClient('mongodb://fixture.invalid', { ...unknown, tlsInsecure: verify });",
    "new MongoClient('mongodb://fixture.invalid', { ...safe, tlsInsecure: false });",
  ].join('\n');
  assertBothWays(source, 'tls-verification-disabled', [3]);
});

test('MongoDB TLS options under computed keys and member assignments are reported', () => {
  const source = [
    "import { MongoClient, type MongoClientOptions } from 'mongodb';",
    "export const computed = new MongoClient('mongodb://db', { ['tlsAllowInvalidCertificates']: true });",
    'export function configure(options: MongoClientOptions) {',
    '  options.tlsInsecure = true;',
    '  options.sslValidate = false;',
    '  options.tlsAllowInvalidHostnames = false;',
    "  options['tlsAllowInvalidCertificates'] = true;",
    "  const key = 'tlsInsecure';",
    '  options[key] = true;',
    '  options[key] = false;',
    '}',
  ].join('\n');
  assertBothWays(source, 'tls-verification-disabled', [2, 4, 5, 7, 9]);
  const unrelated = lint('declare const options: { sslValidate: boolean };\noptions.sslValidate = false;');
  assert.deepEqual(lines(unrelated, 'tls-verification-disabled'), []);
});

test('crypto-js ECB mode held in a variable or a shorthand property is reported', () => {
  const source = [
    "import CryptoJS from 'crypto-js';",
    'const ecb = CryptoJS.mode.ECB;',
    'export function seal(message: string, key: string) {',
    '  const mode = CryptoJS.mode.ECB;',
    '  CryptoJS.AES.encrypt(message, key, { mode });',
    '  return CryptoJS.AES.encrypt(message, key, { mode: ecb });',
    '}',
    'export function safe(message: string, key: string) {',
    '  const mode = CryptoJS.mode.CBC;',
    '  return CryptoJS.AES.encrypt(message, key, { mode });',
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [5, 6]);
});

test('a fixed-IV check needs the global or node:buffer Buffer', () => {
  const findings = lint(
    [
      "import crypto from 'node:crypto';",
      "import { Buffer as NodeBuffer } from 'node:buffer';",
      'class Buffer {',
      '  static alloc(size: number) {',
      '    return crypto.randomBytes(size);',
      '  }',
      '}',
      'export function seal(key: crypto.CipherKey) {',
      "  crypto.createCipheriv('aes-256-cbc', key, Buffer.alloc(16));",
      "  return crypto.createCipheriv('aes-256-cbc', key, NodeBuffer.alloc(16));",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'insecure-cipher'), [10]);
  const shadowed = lint(
    [
      "import crypto from 'node:crypto';",
      'export function seal(key: crypto.CipherKey) {',
      '  const Buffer = { alloc: (size: number) => crypto.randomBytes(size) };',
      "  return crypto.createCipheriv('aes-256-cbc', key, Buffer.alloc(16));",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(lines(shadowed, 'insecure-cipher'), []);
});

test('a WebCrypto IV changed only after the call, or kept in another object, is judged by order', () => {
  const findings = lint(
    [
      "import CryptoJS from 'crypto-js';",
      'export async function seal(key: CryptoKey, data: Uint8Array, items: Uint8Array[]) {',
      '  const late = new Uint8Array(12);',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: late }, key, data);",
      '  crypto.getRandomValues(late);',
      '  const looped = new Uint8Array(12);',
      '  for (const item of items) {',
      "    await crypto.subtle.encrypt({ name: 'AES-GCM', iv: looped }, key, item);",
      '    crypto.getRandomValues(looped);',
      '  }',
      '  const held = new Uint8Array(12);',
      '  const state = { held };',
      '  crypto.getRandomValues(state.held);',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: held }, key, data);",
      '  const listed = new Uint8Array(12);',
      '  const parts = { nonce: listed, all: [listed] };',
      '  crypto.getRandomValues(parts.nonce);',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: listed }, key, data);",
      '  const options = { mode: CryptoJS.mode.ECB };',
      "  const sealed = CryptoJS.AES.encrypt('message', 'key', options);",
      '  options.mode = CryptoJS.mode.CTR;',
      '  return sealed;',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'insecure-cipher'), [4, 19]);
});

test('`let` values never reassigned resolve; a reassigned `let` IV counts as changed', () => {
  const findings = lint(
    [
      "import CryptoJS from 'crypto-js';",
      "import { customAlphabet } from 'nanoid/non-secure';",
      "let makeCode = customAlphabet('0123456789', 6);",
      'export async function seal(key: CryptoKey, data: Uint8Array) {',
      "  let algorithm = { name: 'AES-GCM', iv: new Uint8Array(12) };",
      '  await crypto.subtle.encrypt(algorithm, key, data);',
      '  let iv = new Uint8Array(12);',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, data);",
      '  let options = { mode: CryptoJS.mode.ECB };',
      "  CryptoJS.AES.encrypt('message', 'key', options);",
      '  let fresh = new Uint8Array(12);',
      '  fresh = crypto.getRandomValues(new Uint8Array(12));',
      "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: fresh }, key, data);",
      '  return makeCode();',
      '}',
      'export const resetCode = makeCode();',
    ].join('\n'),
  );
  assert.deepEqual(lines(findings, 'insecure-cipher'), [5, 8, 9]);
  assert.deepEqual(lines(findings, 'insecure-random-for-secret'), [16]);
});

test('fixed WebCrypto IVs from fill, const lengths and node:util TextEncoder are reported', () => {
  const source = [
    "import { TextEncoder } from 'node:util';",
    'const IV_LENGTH = 12;',
    'declare const seed: number;',
    'export async function seal(key: CryptoKey, data: Uint8Array) {',
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(IV_LENGTH) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(12).fill(1) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12).fill(7) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new TextEncoder().encode('static-nonce') }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(12).fill(seed) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12).fill('fixture') }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12).fill(String(seed)) }, key, data);",
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [5, 6, 7, 8, 10]);
});

test('fixed WebCrypto IVs include configured seeds, deterministic full fills and namespace TextEncoder imports', () => {
  const source = [
    "import * as util from 'node:util';",
    'declare const seed: number;',
    'export async function seal(key: CryptoKey, data: Uint8Array) {',
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12, seed).fill(7) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(12).fill('1') }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(12).fill(-1 + 4) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new util.TextEncoder().encode('identity') }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12, seed) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: new Uint8Array(12).fill(seed + 4) }, key, data);",
    "  await crypto.subtle.encrypt({ name: 'AES-GCM', iv: Buffer.alloc(12, seed).fill(7, 2) }, key, data);",
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [4, 5, 6, 7, 8]);
});

test('aliases of nanoid/non-secure and shortid.generate report when their output is a secret', () => {
  const source = [
    "import { nanoid } from 'nanoid/non-secure';",
    "import shortid from 'shortid';",
    'const makeId = nanoid;',
    'const generate = shortid.generate;',
    'export function issue() {',
    '  const resetToken = makeId();',
    '  const apiKey = generate();',
    '  const orderId = generate();',
    '  return { resetToken, apiKey, orderId };',
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'insecure-random-for-secret'), [6, 7]);
});

test('crypto-js and node-forge reached through const aliases and require are reported', () => {
  const source = [
    "const CryptoJS = require('crypto-js');",
    "const AES = require('crypto-js/aes');",
    "const forge = require('node-forge');",
    'export function seal(message: string, key: string) {',
    '  const des = CryptoJS.DES;',
    '  des.encrypt(message, key);',
    "  require('crypto-js').TripleDES.encrypt(message, key);",
    '  AES.encrypt(message, key, { mode: CryptoJS.mode.ECB });',
    '  const cipher = forge.cipher;',
    "  cipher.createCipher('DES-CBC', key);",
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'insecure-cipher'), [6, 7, 8, 10]);
});

test('random character choices flow through bracket access, charAt and token accumulation', () => {
  const source = [
    "const chars = 'abc';",
    "let token = '';",
    'token += chars[Math.floor(Math.random() * chars.length)];',
    'token += chars.charAt(Math.floor(Math.random() * chars.length));',
    'const password = chars[Math.floor(Math.random() * chars.length)];',
    'const color = chars.charAt(Math.floor(Math.random() * chars.length));',
  ].join('\n');
  assertBothWays(source, 'insecure-random-for-secret', [3, 4, 5]);
});

test('crypto-js mode subpaths and destructured ECB aliases are recognized', () => {
  const source = [
    "import CryptoJS from 'crypto-js';",
    "import ecbMode from 'crypto-js/mode-ecb';",
    'const { ECB: blockMode, CTR } = CryptoJS.mode;',
    'CryptoJS.AES.encrypt(text, key, { mode: ecbMode });',
    'CryptoJS.AES.encrypt(text, key, { mode: blockMode });',
    'CryptoJS.AES.encrypt(text, key, { mode: CTR });',
    'const { ECB } = unrelated.mode;',
    'CryptoJS.AES.encrypt(text, key, { mode: ECB });',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [4, 5]);
});

test('Math.random choosing between fixed literals for a secret is reported as contextual', () => {
  const findings = lint(
    [
      "export const sessionSecret = Math.random() < 0.5 ? 'alpha-secret' : 'beta-secret';",
      "export const theme = Math.random() < 0.5 ? 'dark' : 'light';",
    ].join('\n'),
  );
  assert.deepEqual(summary(findings, 'insecure-random-for-secret'), [[1, true]]);
});

test('a negated random condition still chooses between fixed secret literals', () => {
  const source = [
    "const accessToken = !Math.random() ? 'alpha' : 'beta';",
    "const itemName = !Math.random() ? 'first' : 'second';",
  ].join('\n');
  assertBothWays(source, 'insecure-random-for-secret', [1]);
  assert.deepEqual(summary(lint(source), 'insecure-random-for-secret'), [[1, true]]);
});

test('a local module loader does not identify a crypto dependency', () => {
  const source = [
    "import CryptoJS from 'crypto-js';",
    'export function checkLocal(require: (name: string) => typeof CryptoJS) {',
    "  return require('crypto-js').DES;",
    '}',
    'export function checkCipher(require: (name: string) => typeof CryptoJS) {',
    "  return require('crypto-js').DES.encrypt('fixture', 'fixture');",
    '}',
    'export function checkAlias(require: (name: string) => typeof CryptoJS) {',
    "  const { DES } = require('crypto-js');",
    "  return DES.encrypt('fixture', 'fixture');",
    '}',
    'export function inspectImported() {',
    "  return CryptoJS.DES.encrypt('fixture', 'fixture');",
    '}',
  ].join('\n');
  assertBothWays(source, 'insecure-cipher', [13]);
});

test('MongoDB URI TLS checks include sslValidate and stop before fragments', () => {
  const source = [
    "const legacy = 'mongodb://fixture.invalid/?sslValidate=false';",
    "const modern = 'mongodb+srv://fixture.invalid/?tlsInsecure=true#fragment';",
    "const secure = 'mongodb://fixture.invalid/?sslValidate=true';",
    "const ignored = 'mongodb://fixture.invalid/#x?tlsInsecure=true';",
  ].join('\n');
  assertBothWays(source, 'tls-verification-disabled', [1, 2]);
});

test('MongoDB URI precedence requires a proven client and stable options', () => {
  const source = [
    "import { MongoClient as Client, Server } from 'mongodb';",
    "import * as mongodb from 'mongodb';",
    "import mongoose, { createConnection as createMongooseConnection } from 'mongoose';",
    'declare function unrelated(uri: string, configuration: object): unknown;',
    'declare function adjust(options: object): void;',
    'const known = { tlsInsecure: false };',
    'const adjusted = { tlsInsecure: false };',
    'adjust(adjusted);',
    "new Client('mongodb://fixture.invalid/?tlsInsecure=true', known);",
    "new mongodb.MongoClient('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    "unrelated('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    "new Client('mongodb://fixture.invalid/?tlsInsecure=true', adjusted);",
    "mongoose.connect('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    "createMongooseConnection('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    "new Server.MongoClient('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    "mongoose.models.connect('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    'const LocalClient = Client;',
    'const AliasedClient = LocalClient;',
    'const NamespaceClient = mongodb.MongoClient;',
    "new AliasedClient('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    "new NamespaceClient('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
    'let mutable = Client;',
    "new mutable('mongodb://fixture.invalid/?tlsInsecure=true', { tlsInsecure: false });",
  ].join('\n');
  assertBothWays(source, 'tls-verification-disabled', [11, 12, 15, 16, 23]);
});
