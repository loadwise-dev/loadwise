// weak-password-hash, parameter half: argon2, PBKDF2 and scrypt work factors below the OWASP
// minimums, and the @node-rs/bcrypt cost for bcrypt-low-cost.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintBothWays } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'weak-password-hash';

function lines(findings: LocatedFinding[], id = ruleId) {
  return findings.filter((finding) => finding.ruleId === id).map((finding) => finding.line);
}

function findingLines(source: string, id = ruleId) {
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(lines(untyped, id), lines(typed, id));
  return lines(typed, id);
}

test('invalid argon2 passes and legacy PBKDF2 digests are reported', () => {
  const source = [
    "import argon2 from 'argon2';",
    "import { pbkdf2Sync } from 'node:crypto';",
    'export async function store(password: string) {',
    '  await argon2.hash(password, { timeCost: 0 });',
    '  await argon2.hash(password, { timeCost: 1.5 });',
    "  pbkdf2Sync(password, 'salt', 600000, 32, 'md5');",
    "  pbkdf2Sync(password, 'salt', 600000, 32, 'ripemd160');",
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), [4, 5, 6, 7]);
});

test('argon2 memory and time costs below the OWASP table and argon2d are reported', () => {
  const source = [
    "import argon2 from 'argon2';",
    "import { hash, hashSync, Algorithm } from '@node-rs/argon2';",
    'const LOW_MEMORY = 4096;',
    'export async function store(password: string) {',
    '  await argon2.hash(password, { memoryCost: LOW_MEMORY, timeCost: 3 });',
    '  await argon2.hash(password, { type: argon2.argon2d });',
    '  await hash(password, { timeCost: 1 });',
    '  hashSync(password, { memoryCost: 2 ** 14 });',
    '  await hash(password, { algorithm: Algorithm.Argon2d });',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), [5, 6, 7, 8, 9]);
});

test('argon2 settings on the OWASP table, defaults, unknown values and test branches stay quiet', () => {
  const source = [
    "import argon2 from 'argon2';",
    "import { hash } from '@node-rs/argon2';",
    "import other from 'argon-like';",
    'declare const config: { memoryCost: number };',
    'export async function store(password: string) {',
    '  await argon2.hash(password);',
    '  await argon2.hash(password, { memoryCost: 2 ** 16, timeCost: 3, type: argon2.argon2id });',
    '  await hash(password, { memoryCost: 12288, timeCost: 3 });',
    '  await hash(password, { memoryCost: 47104, timeCost: 1 });',
    '  await hash(password, { memoryCost: config.memoryCost });',
    '  await other.hash(password, { memoryCost: 1024, timeCost: 1 });',
    "  if (process.env.NODE_ENV === 'test') await hash(password, { memoryCost: 1024 });",
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), []);
});

test('PBKDF2 and scrypt of a password below the minimums are reported', () => {
  const source = [
    "import crypto, { pbkdf2Sync, scrypt } from 'node:crypto';",
    'export function store(password: string, salt: Buffer, done: () => void) {',
    "  crypto.pbkdf2(password, salt, 10000, 64, 'sha512', done);",
    "  pbkdf2Sync(password, salt, 310_000, 32, 'sha256');",
    '  crypto.scryptSync(password, salt, 64, { N: 1024 });',
    '  scrypt(password, salt, 64, { cost: 2 ** 14 }, done);',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), [3, 4, 5, 6]);
});

test('PBKDF2 and scrypt key derivation, strong settings and unknown digests stay quiet', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'declare const digest: string;',
    'export function derive(password: string, secret: string, salt: Buffer) {',
    "  crypto.pbkdf2Sync(secret, salt, 1000, 32, 'sha256');",
    '  crypto.scryptSync(secret, salt, 32, { N: 1024 });',
    "  crypto.pbkdf2Sync(password, salt, 600_000, 32, 'sha256');",
    "  crypto.pbkdf2Sync(password, salt, 210000, 64, 'sha512');",
    '  crypto.pbkdf2Sync(password, salt, 1000, 64, digest);',
    '  crypto.scryptSync(password, salt, 64, { N: 2 ** 15 });',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), []);
});

test("scrypt without a spelled-out cost keeps Node's default and stays quiet", () => {
  const source = [
    "import crypto, { scrypt } from 'node:crypto';",
    'declare const options: { N?: number };',
    'export function store(password: string, salt: Buffer, done: () => void) {',
    '  crypto.scryptSync(password, salt, 64);',
    '  crypto.scryptSync(password, salt, 64, { maxmem: 64 * 1024 * 1024 });',
    '  scrypt(password, salt, 64, done);',
    '  scrypt(password, salt, 64, () => {});',
    '  crypto.scryptSync(password, salt, 64, { N: 65536 });',
    '  crypto.scryptSync(password, salt, 64, options);',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), []);
});

test('weak-password-hash reads its parameter minimums from rule options', () => {
  const source = [
    "import crypto from 'node:crypto';",
    "import { hash } from '@node-rs/argon2';",
    'export async function store(password: string, salt: Buffer) {',
    "  crypto.pbkdf2Sync(password, salt, 600_000, 32, 'sha256');",
    '  crypto.scryptSync(password, salt, 64, { N: 2 ** 15 });',
    '  await hash(password, { memoryCost: 19456, timeCost: 2 });',
    '}',
  ].join('\n');
  const stricter = { minArgon2MemoryCost: 65536, minPbkdf2Iterations: 1_000_000, minScryptCost: 2 ** 17 };
  const findings = lint(
    source,
    {},
    {
      projectDirectory: 'test/performance/virtual-project',
      ruleOptions: (id) => (id === ruleId ? stricter : undefined),
    },
  );
  assert.deepEqual(lines(findings), [4, 5, 6]);
});

test('only a plain test-environment comparison picks the production branch of a cost', () => {
  const source = [
    "import { hash } from '@node-rs/argon2';",
    'declare const config: { largeMemory: boolean };',
    "const mixed = process.env.NODE_ENV === 'test' || config.largeMemory ? 65536 : 1024;",
    "const testOnly = process.env.NODE_ENV === 'test' ? 65536 : 1024;",
    "const productionOnly = process.env.NODE_ENV !== 'test' ? 1024 : 65536;",
    'export async function store(password: string) {',
    '  await hash(password, { memoryCost: mixed });',
    '  await hash(password, { memoryCost: testOnly });',
    '  await hash(password, { memoryCost: productionOnly });',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), [8, 9]);
});

test('only exact test environment branches in the current function exempt low costs', () => {
  const source = [
    "import { hash } from 'bcrypt';",
    "if (process.env.NODE_ENV === 'test') hash('pass', 4);",
    "if (process.env.NODE_ENV === 'test' || enabled) hash('pass', 4);",
    "if (config.NODE_ENV === 'test') hash('pass', 4);",
    "if (process.env.NODE_ENV === 'test') { function nested() { hash('pass', 4); } }",
    "if (process.env.NODE_ENV !== 'test') hash('pass', 12); else hash('pass', 4);",
  ].join('\n');
  assert.deepEqual(findingLines(source, 'bcrypt-low-cost'), [3, 4, 5]);
});

test('bcrypt-low-cost reports low @node-rs/bcrypt costs', () => {
  const source = [
    "import { hash, hashSync, genSalt } from '@node-rs/bcrypt';",
    'export async function store(password: string) {',
    '  await hash(password, 8);',
    '  hashSync(password, 4);',
    '  await genSalt(6);',
    '  await hash(password, 12);',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source, 'bcrypt-low-cost'), [3, 4, 5]);
});

test('options mutated after their declaration stay quiet', () => {
  const source = [
    "import argon2 from 'argon2';",
    "import crypto from 'node:crypto';",
    'const argonOptions = { memoryCost: 1024 };',
    'argonOptions.memoryCost = 65536;',
    'const scryptOptions = { N: 1024 };',
    'Object.assign(scryptOptions, { N: 2 ** 17, maxmem: 256 * 1024 * 1024 });',
    'export async function store(password: string, salt: Buffer) {',
    '  await argon2.hash(password, argonOptions);',
    '  return crypto.scryptSync(password, salt, 64, scryptOptions);',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source), []);
});

test('bcrypt-low-cost reads the cost option of @node-rs/bcrypt 2', () => {
  const source = [
    "import { hash, genSaltSync } from '@node-rs/bcrypt';",
    'export async function store(password: string) {',
    '  await hash(password, { cost: 8 });',
    '  genSaltSync({ cost: 6 });',
    '  await hash(password, { cost: 12 });',
    '  await hash(password);',
    '}',
  ].join('\n');
  assert.deepEqual(findingLines(source, 'bcrypt-low-cost'), [3, 4]);
});
