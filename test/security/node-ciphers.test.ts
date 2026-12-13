// Node `crypto` cipher findings: IVs filled before use, decipher calls and which findings the
// `aes-256-gcm` rename may fix.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

function cipherFindings(source: string) {
  return lint(source).filter((finding: LocatedFinding) => finding.ruleId === 'insecure-cipher');
}

function lines(findings: LocatedFinding[]) {
  return findings.map((finding: LocatedFinding) => finding.line);
}

test('an IV filled from a random source before use is not a fixed IV', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function seal(key: crypto.CipherKey) {',
    '  const iv = Buffer.alloc(16);',
    '  crypto.randomFillSync(iv);',
    "  crypto.createCipheriv('aes-256-cbc', key, iv);",
    "  crypto.createCipheriv('aes-256-gcm', key, Buffer.alloc(12, crypto.randomBytes(12)));",
    "  crypto.createCipheriv('aes-256-gcm', key, Buffer.alloc(12, process.env.IV_FILL));",
    "  return crypto.createCipheriv('aes-256-gcm', key, Buffer.alloc(12));",
    '}',
  ].join('\n');
  assert.deepEqual(lines(cipherFindings(source)), [7, 8]);
});

test('checking the length of a fixed IV does not randomize it', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function seal(key: crypto.CipherKey) {',
    '  const iv = Buffer.alloc(16);',
    '  if (iv.length !== 16 || iv.byteLength !== 16) throw new Error();',
    "  return crypto.createCipheriv('aes-256-cbc', key, iv);",
    '}',
  ].join('\n');
  assert.deepEqual(lines(cipherFindings(source)), [5]);
});

test('a decipher reads the stored IV and gets no fixed-IV finding', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function open(key: crypto.CipherKey) {',
    '  const iv = Buffer.alloc(16);',
    "  return crypto.createDecipheriv('aes-256-cbc', key, iv);",
    '}',
  ].join('\n');
  assert.deepEqual(lines(cipherFindings(source)), []);
});

test('only a broken createCipheriv algorithm with a fresh IV is marked for the gcm rename', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function run(key: crypto.CipherKey) {',
    "  crypto.createCipheriv('des-ede3-cbc', key, crypto.randomBytes(8));",
    "  crypto.createCipheriv('des-ede3-cbc', key, Buffer.alloc(8));",
    "  crypto.createDecipheriv('des-ede3-cbc', key, crypto.randomBytes(8));",
    "  crypto.createCipheriv('aes-256-gcm', key, Buffer.alloc(12));",
    "  crypto.createCipheriv('aes-256-ecb', key, null);",
    "  crypto.createCipheriv('aes-256-ecb', key, undefined);",
    "  crypto.createCipheriv('aes-256-ecb', key);",
    "  crypto.createCipheriv('aes-256-ecb', key, process.env.IV);",
    "  return crypto.createCipheriv('aes-256-cbc', key, Buffer.alloc(16));",
    '}',
  ].join('\n');
  const marked = cipherFindings(source).map((finding: LocatedFinding) => [finding.line, finding.upgradesToGcm]);
  assert.deepEqual(marked, [
    [3, true],
    [4, undefined],
    [5, undefined],
    [6, undefined],
    [7, undefined],
    [8, undefined],
    [9, undefined],
    [10, undefined],
    [11, undefined],
  ]);
});

test('the RFC 3394 default IV is exempt through an aliased node:buffer import', () => {
  const source = [
    "import crypto from 'node:crypto';",
    "import { Buffer as NodeBuffer } from 'node:buffer';",
    "export const wrap = crypto.createCipheriv('id-aes256-wrap', NodeBuffer.alloc(32), NodeBuffer.alloc(8, 0xa6));",
    "export const badWrap = crypto.createCipheriv('id-aes256-wrap', NodeBuffer.alloc(32), NodeBuffer.alloc(8, 0));",
  ].join('\n');
  assert.deepEqual(lines(cipherFindings(source)), [4]);
});
