// Server actions that sign a user in or only read data, and weak JWT keys under any jsonwebtoken import
// name or held in a TextEncoder const.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

function lines(findings: LocatedFinding[], ruleId: string) {
  return findings
    .filter((finding: LocatedFinding) => finding.ruleId === ruleId)
    .map((finding: LocatedFinding) => finding.line);
}

test('server-action-missing-auth skips sign-in, marks reads contextual and still reports writes', () => {
  const source = [
    "'use server';",
    'declare const db: { post: { findMany(args: object): Promise<unknown>; delete(args: object): Promise<unknown>;',
    '  update(args: object): Promise<unknown> } };',
    'declare function signIn(provider: string, form: FormData): Promise<void>;',
    'export async function login(form: FormData) {',
    "  await signIn('credentials', form);",
    '}',
    'export async function searchProducts(query: string) {',
    '  return db.post.findMany({ where: { title: query } });',
    '}',
    'export async function getPost(id: string) {',
    '  return db.post.update({ where: { id }, data: { views: 1 } });',
    '}',
    'export async function deletePost(id: string) {',
    '  await db.post.delete({ where: { id } });',
    '}',
  ].join('\n');
  const findings = lint(source);
  assert.deepEqual(
    lines(
      findings.filter((finding) => !finding.contextualReason),
      'server-action-missing-auth',
    ),
    [11, 14],
  );
  assert.deepEqual(
    lines(
      findings.filter((finding) => finding.contextualReason),
      'server-action-missing-auth',
    ),
    [8],
  );
});

test('server actions follow local export lists and default exports only', () => {
  const source = [
    "'use server';",
    'async function modify() { await save(); }',
    'const remove = async () => { await save(); };',
    'async function privateHelper() { await save(); }',
    'function outer() { async function modify() { await save(); } }',
    'export { modify as change };',
    'export default remove;',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'server-action-missing-auth'), [2, 3]);
});

test('hono JWT sign and verify follow namespace and named aliases', () => {
  const source = [
    "import * as auth from 'hono/jwt';",
    "import { verify as checkToken } from 'hono/jwt';",
    "auth.sign({}, 'secret');",
    "checkToken('token', 'secret');",
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'jwt-weak-secret-literal'), [3, 4]);
});

test('jwt-weak-secret-literal follows jsonwebtoken under any import name and a const TextEncoder key', () => {
  const source = [
    "import jsonwebtoken from 'jsonwebtoken';",
    "import * as auth from 'jsonwebtoken';",
    "import { jwtVerify } from 'jose';",
    'const key = new TextEncoder().encode("secret");',
    'export function sign(payload: object) {',
    "  return jsonwebtoken.sign(payload, 'secret');",
    '}',
    'export function verify(token: string) {',
    "  return auth.verify(token, 'changeme');",
    '}',
    'export async function verifyConstKey(token: string) {',
    '  return jwtVerify(token, key);',
    '}',
  ].join('\n');
  assert.deepEqual(lines(lint(source), 'jwt-weak-secret-literal'), [6, 9, 12]);
});
test('read actions skip unused nested writes but follow calls to local helpers', () => {
  const source = [
    "'use server';",
    'export async function getItem() { function store() { db.update({}); } return 1; }',
    'export async function readItem() { function store() { db.update({}); } store(); }',
    'export async function findItem() { const store = () => db.delete({}); store(); }',
    'export async function getOther() { (() => db.create({}))(); }',
  ].join('\n');
  const findings = lint(source);
  assert.deepEqual(
    lines(
      findings.filter((finding) => !finding.contextualReason),
      'server-action-missing-auth',
    ),
    [3, 4, 5],
  );
  assert.deepEqual(
    lines(
      findings.filter((finding) => finding.contextualReason),
      'server-action-missing-auth',
    ),
    [2],
  );
});

test('JWT byte keys need an unchanged TextEncoder result', () => {
  for (const initializer of [
    "const key = codec.encode('session');",
    "const key = new TextEncoder().encode('secret'); randomFillSync(key);",
    "const key = new TextEncoder().encode('secret'); key[0] = 4;",
    "class TextEncoder { encode(value: string) { return randomBytes(32); } } const key = new TextEncoder().encode('secret');",
  ]) {
    const source = ["import { jwtVerify } from 'jose';", initializer, 'jwtVerify(token, key);'].join('\n');
    assert.deepEqual(lines(lint(source), 'jwt-weak-secret-literal'), [], initializer);
  }
});
