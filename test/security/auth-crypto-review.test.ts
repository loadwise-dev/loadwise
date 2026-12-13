// Password storage and digest findings: hyphenated digest names, digest-auth exemptions scoped to the
// hashing function, project services that hash before writing, and the per-object sample check.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

function lines(findings: LocatedFinding[], ruleId: string) {
  return findings
    .filter((finding: LocatedFinding) => finding.ruleId === ruleId)
    .map((finding: LocatedFinding) => finding.line);
}

test("hyphenated digest names such as 'sha-1' and 'SHA-256' are weak password hashes", () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function store(password: string) {',
    "  const legacyHash = crypto.createHash('sha-1').update(password).digest('hex');",
    "  const modernHash = crypto.createHash('SHA-256').update(password).digest('hex');",
    "  crypto.createHash('sha1-').update(password).digest('hex');",
    '  return [legacyHash, modernHash];',
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'weak-password-hash'), [3, 4]);
});

test("weak-hash reports a request token hashed with 'sha-1'", () => {
  const source = [
    "import crypto from 'node:crypto';",
    "import express from 'express';",
    'const app = express();',
    "app.get('/x', (req, res) => {",
    "  const tokenDigest = crypto.createHash('sha-1').update(req.headers.authorization).digest('hex');",
    '  res.send(tokenDigest);',
    '});',
  ].join('\n');
  assert.deepEqual(lines(lint(source, stubs.express), 'weak-hash'), [5]);
  for (const algorithm of ['Sha-1', 'sHa1', 'Md5']) {
    const mixedCase = source.replace('sha-1', algorithm);
    assert.deepEqual(lines(lint(mixedCase, stubs.express), 'weak-hash'), [5], algorithm);
  }
});

test('a WWW-Authenticate header in a sibling function does not hide a password hash', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function challenge(res: { set(name: string, value: string): void }) {',
    "  res.set('WWW-Authenticate', 'Basic');",
    '}',
    'export function storePassword(password: string, res: any, username: string, realm: string) {',
    "  const passwordHash = crypto.createHash('md5').update(password).digest('hex');",
    "  res.set('WWW-Authenticate', 'Basic');",
    "  crypto.createHash('md5').update(username + ':salt:' + password).digest('hex');",
    "  crypto.createHash('md5').update(username + ':my-realm:' + password).digest('hex');",
    "  crypto.createHash('md5').update(username).update(':').update(realm).update(':').update(password).digest('hex');",
    '  return passwordHash;',
    '}',
    'export function digestHa1(username: string, realm: string, password: string) {',
    "  return crypto.createHash('md5').update(`${username}:${realm}:${password}`).digest('hex');",
    '}',
    'export function digestHa1Joined(username: string, realm: string, password: string) {',
    "  return crypto.createHash('md5').update(username + ':' + realm + ':' + password).digest('hex');",
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'weak-password-hash'), [6, 8]);
});

test('a salted three-part password hash is not a Digest HA1 value', () => {
  const source = [
    "import crypto from 'node:crypto';",
    'export function storeHa1(password: string, username: string, salt: string) {',
    "  return crypto.createHash('md5').update(`${salt}:${username}:${password}`).digest('hex');",
    '}',
    'export function digestPassword(username: string, password: string) {',
    "  return crypto.createHash('md5').update(username + ':' + 'salt' + ':' + password).digest('hex');",
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'weak-password-hash'), [3, 6]);
});

test('a project service that hashes the password before its write is not a plaintext write', () => {
  const source = [
    "import express from 'express';",
    "import bcrypt from 'bcrypt';",
    'declare const prisma: { user: { create(args: { data: object }): Promise<unknown> } };',
    'class UserService {',
    '  async create(input: { email: string; password: string }) {',
    '    const hashed = await bcrypt.hash(input.password, 12);',
    '    return prisma.user.create({ data: { email: input.email, passwordHash: hashed } });',
    '  }',
    '}',
    'class AuditLog {',
    '  async create(entry: { email: string; password: string }) {',
    '    await bcrypt.hash(entry.email, 12); return prisma.user.create({ data: entry });',
    '  }',
    '}',
    'const userService = new UserService();',
    'const auditLog = new AuditLog();',
    'const app = express();',
    "app.post('/signup', async (req, res) => {",
    '  await userService.create({ email: req.body.email, password: req.body.password });',
    '  await auditLog.create({ email: req.body.email, password: req.body.password });',
    '  await prisma.user.create({ data: { email: req.body.email, password: req.body.password } });',
    '  res.send({});',
    '});',
  ].join('\n');
  assert.deepEqual(lines(lint(source, stubs.express), 'plaintext-password-storage'), [20, 21]);
});

test('the sample-persona check reads each object literal once, not once per string inside it', (context) => {
  const propertyCount = 2000;
  const properties = Array.from({ length: propertyCount }, (_, index) => `  key${index}: 'value number ${index}',`);
  const source = ['export const catalog = {', ...properties, '};'].join('\n');
  const regexTests = context.mock.method(RegExp.prototype, 'test');
  lint(source);
  const personaTests = regexTests.mock.calls.filter(
    (call) => call.this instanceof RegExp && call.this.source.includes('john'),
  ).length;
  regexTests.mock.restore();
  assert.ok(personaTests <= 2 * propertyCount, `${personaTests} persona tests for ${propertyCount} strings`);
});
