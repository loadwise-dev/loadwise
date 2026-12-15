import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintBothWays, sourceFileNamed } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import type { Finding } from '../../lib/shared/types.js';

const jwtTypes = {
  'node_modules/@types/jsonwebtoken/index.d.ts': [
    'export declare function sign(payload: object | string, key: string | Buffer, options?: object): string;',
    'export declare function verify(token: string, key: string | Buffer | Function, options?: object): any;',
    'export declare function decode(token: string, options?: object): any;',
  ].join('\n'),
};
const nestJwtTypes = {
  'node_modules/@nestjs/jwt/index.d.ts': [
    'export declare class JwtModule { static register(options: object): object; }',
    'export declare class JwtService {',
    '  decode(token: string): any; verify(token: string): any;',
    '  sign(payload: object, options?: object): string; signAsync(payload: object, options?: object): Promise<string>;',
    '}',
  ].join('\n'),
  'node_modules/@nestjs/common/index.d.ts': 'export declare function Module(metadata: object): ClassDecorator;',
};

function summary(findings: Finding[], ruleId: string) {
  return findings
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]);
}

test('jwt-decode-for-auth reports a decoded payload that becomes the request user or runs in an auth function', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    'export function authenticate(req, res, next) {',
    '  const claims = jwt.decode(req.headers.authorization);',
    '  req.user = claims;',
    '  next();',
    '}',
    'export function loadUser(token: string, db) {',
    '  const payload = jwt.decode(token) as any;',
    '  return db.user.findUnique({ where: { id: payload.sub } });',
    '}',
    'export class AuthGuard {',
    '  canActivate(context) {',
    '    const request = context.switchToHttp().getRequest();',
    '    return Boolean(jwt.decode(request.headers.authorization));',
    '  }',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, jwtTypes);
  assert.deepEqual(summary(typed, 'jwt-decode-for-auth'), [
    [3, false],
    [8, false],
    [14, false],
  ]);
  assert.deepEqual(summary(untyped, 'jwt-decode-for-auth'), summary(typed, 'jwt-decode-for-auth'));
});

test('jwt-decode-for-auth recognises NestJS JwtService and jwt-decode', () => {
  const findings = lint(
    [
      "import { JwtService } from '@nestjs/jwt';",
      "import { jwtDecode } from 'jwt-decode';",
      'export class Guard {',
      '  constructor(private readonly jwtService: JwtService) {}',
      '  canActivate(context) {',
      '    const user = this.jwtService.decode(context.token);',
      '    const other = jwtDecode(context.token);',
      '    return Boolean(user && other);',
      '  }',
      '}',
    ].join('\n'),
    nestJwtTypes,
  );
  assert.deepEqual(summary(findings, 'jwt-decode-for-auth'), [
    [6, false],
    [7, false],
  ]);
});

test('jwt-decode-for-auth is contextual outside auth code and silent for verified or housekeeping reads', () => {
  const { typed, untyped } = lintBothWays(
    [
      "import jwt from 'jsonwebtoken';",
      'export function describe(token: string) {',
      '  const claims = jwt.decode(token);',
      '  return JSON.stringify(claims);',
      '}',
      'export function verifiedFirst(token: string, key: string) {',
      '  jwt.verify(token, key, { algorithms: ["HS256"] });',
      '  return jwt.decode(token);',
      '}',
      'export function expiry(token: string) {',
      '  const decoded = jwt.decode(token) as any;',
      '  return decoded && decoded.exp;',
      '}',
      'export function expiredAlready(token: string) {',
      '  return (jwt.decode(token) as any)?.exp < Date.now() / 1000;',
      '}',
      'export function keyId(token: string) {',
      '  return jwt.decode(token, { complete: true })?.header.kid;',
      '}',
      "import { verify as verifySignature } from 'jsonwebtoken';",
      'export function authenticateWithAlias(token: string, publicKey: string) {',
      "  verifySignature(token, publicKey, { algorithms: ['RS256'] });",
      '  return jwt.decode(token, { complete: true });',
      '}',
      'export function decodeBeforeAliasVerify(token: string, publicKey: string) {',
      '  const claims = jwt.decode(token, { complete: true });',
      "  verifySignature(token, publicKey, { algorithms: ['RS256'] });",
      '  return claims;',
      '}',
    ].join('\n'),
    jwtTypes,
  );
  assert.deepEqual(summary(typed, 'jwt-decode-for-auth'), [
    [3, true],
    [26, true],
  ]);
  assert.deepEqual(summary(untyped, 'jwt-decode-for-auth'), summary(typed, 'jwt-decode-for-auth'));
});

test('jwt-decode-for-auth treats housekeeping reads under a complete token payload like top-level ones', () => {
  const { typed, untyped } = lintBothWays(
    [
      "import jwt from 'jsonwebtoken';",
      'export function keyForToken(token: string, keys: any[]) {',
      '  const decoded = jwt.decode(token, { complete: true }) as any;',
      '  if (!decoded?.header?.kid || !decoded.payload) throw new Error("invalid");',
      '  return keys.find((key) => key.kid === decoded.header.kid);',
      '}',
      'export function expiredCompleteToken(token: string) {',
      '  const decoded = jwt.decode(token, { complete: true }) as any;',
      '  if (!decoded) return true;',
      '  return decoded.payload.exp < Date.now() / 1000;',
      '}',
      'export function completeRole(token: string) {',
      '  const decoded = jwt.decode(token, { complete: true }) as any;',
      '  return decoded.payload.role;',
      '}',
      'export function payloadOnlyChecked(token: string) {',
      '  const decoded = jwt.decode(token, { complete: true }) as any;',
      '  return !decoded.payload;',
      '}',
    ].join('\n'),
    jwtTypes,
  );
  assert.deepEqual(summary(typed, 'jwt-decode-for-auth'), [
    [13, true],
    [17, true],
  ]);
  assert.deepEqual(summary(untyped, 'jwt-decode-for-auth'), summary(typed, 'jwt-decode-for-auth'));
});

test('jwt-decode-for-auth reports an unverified expiry that decides access in an auth function', () => {
  const { typed, untyped } = lintBothWays(
    [
      "import jwt from 'jsonwebtoken';",
      'export function isAuthenticated(token: string) {',
      '  const decoded = jwt.decode(token, { complete: true }) as any;',
      '  return decoded.payload.exp > Date.now() / 1000;',
      '}',
      'export function authenticate(req, res, next) {',
      '  const decoded = jwt.decode(req.headers.authorization) as any;',
      '  if (!decoded || decoded.exp < Date.now() / 1000) return res.sendStatus(401);',
      '  next();',
      '}',
      'export const authorized = (token: string) => (jwt.decode(token) as any)?.exp > Date.now() / 1000;',
      'export function authExpiresAt(token: string) {',
      '  const decoded = jwt.decode(token, { complete: true }) as any;',
      '  const expiresAt = decoded.payload.exp * 1000;',
      '  return { kid: decoded.header.kid, expiresAt };',
      '}',
      'export function authenticateVerified(req, res, next) {',
      '  const decoded = jwt.decode(req.headers.authorization, { complete: true }) as any;',
      '  if (decoded.payload.exp < Date.now() / 1000) return res.sendStatus(401);',
      '  jwt.verify(req.headers.authorization, process.env.SECRET);',
      '  next();',
      '}',
      'export function authenticateNestedVerified(token: string) {',
      '  const decoded = jwt.decode(token) as any;',
      '  if (decoded) {',
      '    if (decoded.exp < Date.now() / 1000) return false;',
      '  }',
      '  jwt.verify(token, process.env.SECRET);',
      '  return true;',
      '}',
    ].join('\n'),
    jwtTypes,
  );
  assert.deepEqual(summary(typed, 'jwt-decode-for-auth'), [
    [3, false],
    [7, false],
    [11, false],
  ]);
  assert.deepEqual(summary(untyped, 'jwt-decode-for-auth'), summary(typed, 'jwt-decode-for-auth'));
});

test('jwt-decode-for-auth keeps a browser jwt-decode expiry check quiet but reports a server decode', () => {
  const browserFindings = lint(
    [
      "import { Injectable } from '@angular/core';",
      "import { jwtDecode } from 'jwt-decode';",
      '@Injectable()',
      'export class AuthService {',
      '  isAuthenticated(token: string) {',
      '    return jwtDecode<{ exp: number }>(token).exp > Date.now() / 1000;',
      '  }',
      '  canActivate(token: string) {',
      '    const decoded = jwtDecode<{ exp: number }>(token);',
      '    if (decoded.exp < Date.now() / 1000) return false;',
      '    return true;',
      '  }',
      '}',
    ].join('\n'),
    {
      ...jwtTypes,
      'node_modules/@angular/core/index.d.ts': 'export declare function Injectable(): ClassDecorator;',
      'node_modules/jwt-decode/index.d.ts': 'export declare function jwtDecode<T = any>(token: string): T;',
    },
  );
  assert.deepEqual(summary(browserFindings, 'jwt-decode-for-auth'), []);

  const serverFindings = lint(
    [
      "import { jwtDecode } from 'jwt-decode';",
      "import jwt from 'jsonwebtoken';",
      'export class ServerAuthService {',
      '  canActivate(token: string) {',
      '    const decoded = jwtDecode<{ exp: number }>(token);',
      '    if (decoded.exp < Date.now() / 1000) return false;',
      '    return true;',
      '  }',
      '  authenticateServer(token: string) {',
      '    return (jwt.decode(token) as any).exp > Date.now() / 1000;',
      '  }',
      '  authenticateNestedHelper(token: string) {',
      '    const decoded = jwt.decode(token) as any;',
      '    function unused() { jwt.verify(token, process.env.SECRET); }',
      '    if (decoded.exp < Date.now() / 1000) return false;',
      '    return true;',
      '  }',
      '  authenticateAfterGrant(token: string) {',
      '    const decoded = jwt.decode(token) as any;',
      '    if (decoded.exp > Date.now() / 1000) return true;',
      '    jwt.verify(token, process.env.SECRET);',
      '    return false;',
      '  }',
      '}',
    ].join('\n'),
    {
      ...jwtTypes,
      'node_modules/jwt-decode/index.d.ts': 'export declare function jwtDecode<T = any>(token: string): T;',
    },
  );
  assert.deepEqual(summary(serverFindings, 'jwt-decode-for-auth'), [
    [5, false],
    [10, false],
    [13, false],
    [19, false],
  ]);
});

test('server actions and Remix loaders still require verified claims in JSX files', () => {
  const server = "import jwt from 'jsonwebtoken';\nexport function loader(req) { req.user = jwt.decode(req.token); }";
  const files = {
    ...jwtTypes,
    'route.tsx': "import React from 'react';\n" + server,
    'actions.jsx': "'use server';\n" + server.replace('loader', 'authenticate'),
    'client.tsx': "'use client';\n" + server.replace('loader', 'render'),
  };
  withProgram('', files, (program) => {
    for (const file of ['route.tsx', 'actions.jsx', 'client.tsx']) {
      const findings = analyzeFile(program, sourceFileNamed(program, file));
      assert.equal(summary(findings, 'jwt-decode-for-auth').length, file === 'client.tsx' ? 0 : 1, file);
    }
  });
});

test('jwt-decode-for-auth ignores other libraries named decode and front-end files', () => {
  assert.deepEqual(
    lint(
      [
        "import { decode } from 'html-entities';",
        'export function authenticate(req, res, next) { req.user = decode(req.body.text); next(); }',
      ].join('\n'),
    ).filter((finding: Finding) => finding.ruleId === 'jwt-decode-for-auth'),
    [],
  );
});

test('jwt-verify-without-algorithms is default for asymmetric keys and key callbacks, contextual for shared secrets', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    "import fs from 'node:fs';",
    "const publicKey = fs.readFileSync('key.pem');",
    'export function check(token: string, secret: string, getKey: (header: any, done: any) => void) {',
    '  jwt.verify(token, publicKey);',
    '  jwt.verify(token, getKey, {}, () => {});',
    '  jwt.verify(token, process.env.JWT_PUBLIC_KEY!, { audience: "api" });',
    '  jwt.verify(token, secret);',
    '  jwt.verify(token, secret, (error, decoded) => decoded);',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, jwtTypes);
  assert.deepEqual(summary(typed, 'jwt-verify-without-algorithms'), [
    [5, false],
    [6, false],
    [7, false],
    [8, true],
    [9, true],
  ]);
  assert.deepEqual(summary(untyped, 'jwt-verify-without-algorithms'), summary(typed, 'jwt-verify-without-algorithms'));
});

test('jwt-verify-without-algorithms reports a callback in the options position and algorithms set to nothing', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    'type Done = (error: unknown, decoded: unknown) => void;',
    'function onVerified(error: unknown, decoded: unknown) {}',
    'export function check(token: string, publicKey: string, finish: Done, callback: object) {',
    '  jwt.verify(token, publicKey, (error, decoded) => {});',
    '  jwt.verify(token, publicKey, finish);',
    '  jwt.verify(token, publicKey, onVerified);',
    '  jwt.verify(token, publicKey, { algorithms: undefined });',
    '  jwt.verify(token, publicKey, { algorithms: null, audience: "api" });',
    '  jwt.verify(token, publicKey, callback);',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, jwtTypes);
  assert.deepEqual(
    summary(typed, 'jwt-verify-without-algorithms').map(([line]) => line),
    [5, 6, 7, 8, 9],
  );
  assert.deepEqual(summary(untyped, 'jwt-verify-without-algorithms'), summary(typed, 'jwt-verify-without-algorithms'));
});

test('jwt-verify-without-algorithms is silent when algorithms are pinned, options are not literal, or the call is another verify', () => {
  const findings = lint(
    [
      "import jwt from 'jsonwebtoken';",
      "import { createVerify } from 'node:crypto';",
      "const pinned = { algorithms: ['RS256' as const] };",
      'export function check(token: string, publicKey: string, options: object, verifier: { verify(a: string, b: string): boolean }) {',
      "  jwt.verify(token, publicKey, { algorithms: ['RS256'] });",
      '  jwt.verify(token, publicKey, pinned);',
      '  jwt.verify(token, publicKey, options);',
      '  jwt.verify(token, publicKey, { ...options });',
      '  verifier.verify(token, publicKey);',
      '}',
    ].join('\n'),
    jwtTypes,
  );
  assert.deepEqual(summary(findings, 'jwt-verify-without-algorithms'), []);
});

test('jwt-none-algorithm follows signing options and jose headers but ignores unrelated algorithms', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    "import { SignJWT } from 'jose';",
    "const options = { algorithm: 'none' };",
    "jwt.sign({}, 'key', options);",
    "new SignJWT({}).setProtectedHeader({ alg: 'none' }).sign(key);",
    "other.sign({ algorithm: 'none' });",
    "other.setProtectedHeader({ alg: 'none' });",
  ].join('\n');
  const findings = lintBothWays(source, jwtTypes);
  for (const report of [findings.typed, findings.untyped])
    assert.deepEqual(summary(report, 'jwt-none-algorithm'), [
      [3, false],
      [5, false],
    ]);
  assert.deepEqual(summary(lint("export const compression = { algorithms: ['none'] };"), 'jwt-none-algorithm'), []);
});

test('JWT shorthand lists and undefined expiry options preserve the actual values', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    "const algorithms = ['none'];",
    "jwt.verify('token', 'key', { algorithms });",
    "jwt.sign({ sub: '1' }, 'key', { expiresIn: undefined });",
  ].join('\n');
  const findings = lint(source, jwtTypes);
  assert.deepEqual(summary(findings, 'jwt-none-algorithm'), [[2, false]]);
  assert.deepEqual(summary(findings, 'jwt-sign-without-expiry'), [[4, false]]);
});

test('jwt-none-algorithm reports none in an algorithms list or a sign call, and nothing else', () => {
  const findings = lint(
    [
      "import jwt from 'jsonwebtoken';",
      "export const strategy = { algorithms: ['HS256', 'none'] };",
      "export const token = jwt.sign({ sub: '1' }, 'k', { algorithm: 'none', expiresIn: 60 });",
      "export const fine = { algorithms: ['RS256'], algorithm: 'RS256' };",
      "export const unrelated = { algorithm: 'none' };",
      'export const nonString = { algorithms: [none] };',
      'declare const none: string;',
    ].join('\n'),
    jwtTypes,
  );
  assert.deepEqual(summary(findings, 'jwt-none-algorithm'), [
    [2, false],
    [3, false],
  ]);
});

test('jwt-sign-without-expiry is default for literal payloads, contextual otherwise, silent with expiry', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    'export function issue(user: { id: string }, claims: object, key: string) {',
    '  jwt.sign({ sub: user.id }, key);',
    '  jwt.sign({ sub: user.id }, key, { algorithm: "HS256" });',
    '  jwt.sign(claims, key);',
    '  jwt.sign({ sub: user.id }, key, { expiresIn: "15m" });',
    '  jwt.sign({ sub: user.id, exp: 1 }, key);',
    '  jwt.sign({ sub: user.id }, key, claims);',
    '  jwt.sign("raw", key);',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, jwtTypes);
  assert.deepEqual(summary(typed, 'jwt-sign-without-expiry'), [
    [3, false],
    [4, false],
    [5, true],
  ]);
  assert.deepEqual(summary(untyped, 'jwt-sign-without-expiry'), summary(typed, 'jwt-sign-without-expiry'));
});

test('a missing or nullish exp does not establish a JWT expiry', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    'function issue(key: string, opts: { exp?: number }) {',
    '  jwt.sign({ exp: undefined }, key);',
    '  jwt.sign({ exp: null }, key);',
    '  jwt.sign({ exp: opts.exp }, key);',
    '  jwt.sign({ exp: opts.exp ?? 100 }, key);',
    '}',
  ].join('\n');
  const { typed } = lintBothWays(source, jwtTypes);
  assert.deepEqual(summary(typed, 'jwt-sign-without-expiry'), [
    [3, false],
    [4, false],
    [5, false],
  ]);
});

test('jwt-sign-without-expiry applies only the Nest registration of the signing provider', () => {
  const source = [
    "import { JwtService } from '@nestjs/jwt';",
    'export class ScopedService {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  issue() { return this.jwt.sign({ sub: "user" }); }',
    '}',
    'export class OtherService {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  issue() { return this.jwt.signAsync({ sub: "user" }); }',
    '  short() { return this.jwt.sign({ sub: "user" }, { expiresIn: "30s" }); }',
    '  claim() { return this.jwt.sign({ sub: "user", exp: 42 }); }',
    '}',
  ].join('\n');
  const files = {
    ...nestJwtTypes,
    'scoped.module.ts': [
      "import { Module as NestModule } from '@nestjs/common';",
      "import { JwtModule as Tokens } from '@nestjs/jwt';",
      "import { ScopedService as Provider } from './main';",
      'const signOptions = { expiresIn: "15m" };',
      'const options = { signOptions };',
      '@NestModule({ imports: [Tokens.register(options)], providers: [Provider] })',
      'export class ScopedModule {}',
    ].join('\n'),
    'other.module.ts': [
      "import { Module } from '@nestjs/common';",
      "import * as jwt from '@nestjs/jwt';",
      "import { OtherService } from './main';",
      '@Module({ imports: [jwt.JwtModule.register({})], providers: [OtherService] })',
      'export class OtherModule {}',
    ].join('\n'),
  };
  const { typed, untyped } = lintBothWays(source, files);
  assert.deepEqual(summary(typed, 'jwt-sign-without-expiry'), [[8, false]]);
  assert.deepEqual(summary(untyped, 'jwt-sign-without-expiry'), [[8, false]]);
});

test('jwt-sign-without-expiry is contextual when the injected Nest configuration cannot be resolved', () => {
  const source = [
    "import { Module } from '@nestjs/common';",
    "import { JwtService } from '@nestjs/jwt';",
    'export class Service {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  issue() { return this.jwt.sign({ sub: "user" }); }',
    '}',
    'const JwtModule = { register: (options: object) => options };',
    '@Module({ imports: [JwtModule.register({ signOptions: { expiresIn: 60 } })], providers: [Service] })',
    'export class AuthModule {}',
  ].join('\n');
  assert.deepEqual(summary(lint(source, nestJwtTypes), 'jwt-sign-without-expiry'), [[5, true]]);
});

test('jwt-sign-without-expiry does not rely on an imported default when a local provider overrides JwtService', () => {
  const source = [
    "import { Module } from '@nestjs/common';",
    "import { JwtModule, JwtService as TokenService } from '@nestjs/jwt';",
    'export class Service {',
    '  constructor(private readonly jwt: TokenService) {}',
    '  issue() { return this.jwt.sign({ sub: "user" }); }',
    '}',
    '@Module({',
    '  imports: [JwtModule.register({ signOptions: { expiresIn: 60 } })],',
    '  providers: [Service, { provide: TokenService, useValue: localService }],',
    '})',
    'export class AuthModule {}',
    'declare const localService: TokenService;',
  ].join('\n');
  assert.deepEqual(summary(lint(source, nestJwtTypes), 'jwt-sign-without-expiry'), [[5, true]]);
});

test('jwt verify only reads options from an isolated const object', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    'export function check(value: string, key: string, consume: (options: object) => void) {',
    '  const isolated = { audience: "api" };',
    '  jwt.verify(value, key, isolated);',
    '  const configured = { algorithms: undefined };',
    '  Object.assign(configured, { algorithms: ["RS256"] });',
    '  jwt.verify(value, key, configured);',
    '  const shared = { audience: "api" };',
    '  consume(shared);',
    '  jwt.verify(value, key, shared);',
    '}',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, jwtTypes);
  for (const findings of [typed, untyped]) {
    assert.deepEqual(summary(findings, 'jwt-verify-without-algorithms'), [[4, true]]);
  }
});
