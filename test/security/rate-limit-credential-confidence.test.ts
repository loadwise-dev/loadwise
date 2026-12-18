import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf } from './exposure-helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'auth-route-without-rate-limit';

function confidenceOf(source: string, files: Record<string, string> = {}) {
  return findingsOf(ruleId, source, files).map((finding: LocatedFinding) => finding.confidence);
}

test('a login handler that compares a password hash is confirmed', () => {
  const source = `import express from 'express';
import bcrypt from 'bcrypt';
const app = express();
declare const users: { find(name: string): Promise<{ hash: string }> };
app.post('/login', async (req: any, res: any) => {
  const user = await users.find(req.body.name);
  res.json({ ok: await bcrypt.compare(req.body.password, user.hash) });
});`;
  const [finding] = findingsOf(ruleId, source);
  assert.equal(finding.confidence, 'confirmed');
  assert.match(String(finding.confidenceReason), /bcrypt compare/);
  assert.equal(finding.contextualReason, undefined);
});

test('a credential check reached through a project helper or a named handler is confirmed', () => {
  const source = `import express from 'express';
import { checkPassword } from './auth';
const app = express();
async function login(req: any, res: any) {
  res.json({ ok: await checkPassword(req.body.password) });
}
app.post('/login', login);`;
  const auth = `import { verify } from 'argon2';
export async function checkPassword(password: string) {
  return verify('stored-hash', password);
}`;
  assert.deepEqual(confidenceOf(source, { 'auth.ts': auth }), ['confirmed']);
});

test('timingSafeEqual, an OTP verify and passport local strategy are credential checks', () => {
  const source = `import express from 'express';
import { timingSafeEqual } from 'node:crypto';
import { authenticator } from 'otplib';
import passport from 'passport';
const app = express();
app.post('/token', (req: any, res: any) => res.json(timingSafeEqual(Buffer.from(req.body.apiKey), Buffer.from('k'))));
app.post('/verify-otp', (req: any, res: any) => res.json(authenticator.verify({ token: req.body.code, secret: 's' })));
app.post('/sign-in', passport.authenticate('local'), (req: any, res: any) => res.end());`;
  assert.deepEqual(confidenceOf(source), ['confirmed', 'confirmed', 'confirmed']);
});

test('a credential route that does not verify credentials keeps the review-first tier', () => {
  const source = `import express from 'express';
import passport from 'passport';
const app = express();
app.post('/login', (req: any, res: any) => res.redirect('/'));
app.post('/sign-in', passport.authenticate('github'), (req: any, res: any) => res.end());
app.post('/register', (req: any, res: any) => res.render('register'));`;
  assert.deepEqual(confidenceOf(source), [undefined, undefined, undefined]);
});

test('a same-named compare from another package is not a credential check', () => {
  const source = `import express from 'express';
import { compare } from './semver';
const app = express();
app.post('/login', (req: any, res: any) => res.json(compare(req.body.a, req.body.b)));`;
  const semver = 'export function compare(a: string, b: string) { return a === b; }';
  assert.deepEqual(confidenceOf(source, { 'semver.ts': semver }), [undefined]);
});

test('a contextual finding keeps its credential evidence for the settings to combine', () => {
  const source = `import express from 'express';
import rateLimit from 'express-rate-limit';
import bcrypt from 'bcrypt';
const app = express();
const api = express.Router();
api.use(rateLimit({ max: 5 }));
app.post('/login', (req: any, res: any) => res.json(bcrypt.compareSync(req.body.password, 'hash')));`;
  const [finding] = findingsOf(ruleId, source);
  assert.ok(finding.contextualReason);
  assert.equal(finding.confidence, 'confirmed');
});

test('a Nest login method that verifies a password is confirmed', () => {
  const source = `import { Controller, Post, Body } from '@nestjs/common';
import * as bcrypt from 'bcryptjs';
@Controller('auth')
export class AuthController {
  @Post('login')
  login(@Body() body: { password: string }) {
    return bcrypt.compareSync(body.password, 'hash');
  }
}`;
  assert.deepEqual(confidenceOf(source), ['confirmed']);
});

test('a handler held in an object property is followed to its credential check', () => {
  const source = `import express from 'express';
import bcrypt from 'bcrypt-nodejs';
const app = express();
const sessionHandler = {
  login: (req: any, res: any) => res.json(bcrypt.compareSync(req.body.password, 'hash')),
};
app.post('/login', sessionHandler.login);`;
  assert.deepEqual(confidenceOf(source), ['confirmed']);
});

test('token verification, signup hashing and webhook signatures are not credential guessing surfaces', () => {
  const source = `import express from 'express';
import jwt from 'jsonwebtoken';
import { jwtVerify } from 'jose';
import { createHmac, scryptSync, timingSafeEqual } from 'node:crypto';
const app = express();
app.post('/token', (req: any, res: any) => res.json(jwt.verify(req.body.token, 'secret')));
app.post('/auth/token', async (req: any, res: any) => res.json(await jwtVerify(req.body.token, new Uint8Array())));
app.post('/register', (req: any, res: any) => res.json({ hash: scryptSync(req.body.password, 'salt', 64) }));
app.post('/login', (req: any, res: any) => {
  const expected = createHmac('sha256', 'k').update(req.body.payload).digest();
  res.json(timingSafeEqual(expected, Buffer.from(req.headers.signature)));
});`;
  assert.deepEqual(confidenceOf(source), [undefined, undefined, undefined, undefined]);
});

test('scrypt or pbkdf2 compared with a stored hash in the handler flow is a credential check', () => {
  const source = `import express from 'express';
import { pbkdf2Sync, scryptSync, timingSafeEqual } from 'node:crypto';
const app = express();
declare const user: { passwordHash: Buffer; storedHash: string };
app.post('/login', (req: any, res: any) => {
  const derived = scryptSync(req.body.password, 'salt', 64);
  res.json(timingSafeEqual(derived, user.passwordHash));
});
app.post('/sign-in', (req: any, res: any) => {
  const derived = pbkdf2Sync(req.body.password, 'salt', 1000, 64, 'sha512').toString('hex');
  res.json(derived === user.storedHash);
});`;
  assert.deepEqual(confidenceOf(source), ['confirmed', 'confirmed']);
});
