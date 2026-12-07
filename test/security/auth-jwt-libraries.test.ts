import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintBothWays } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const joseTypes = {
  'node_modules/jose/index.d.ts': [
    'export declare function decodeJwt(token: string): any;',
    'export declare function jwtVerify(token: string, key: unknown, options?: object): Promise<any>;',
    'export declare class SignJWT {',
    '  constructor(payload?: object);',
    '  setProtectedHeader(header: object): this; setIssuedAt(): this; setExpirationTime(time: string | number): this;',
    '  sign(key: unknown): Promise<string>;',
    '}',
    'export declare class UnsecuredJWT {',
    '  constructor(payload?: object);',
    '  setIssuedAt(): this; encode(): string;',
    '  static decode(token: string): any;',
    '}',
  ].join('\n'),
};
const fastJwtTypes = {
  'node_modules/fast-jwt/index.d.ts': [
    'export declare function createSigner(options?: object): (payload: object) => string;',
    'export declare function createVerifier(options?: object): (token: string) => any;',
    'export declare function createDecoder(options?: object): (token: string) => any;',
  ].join('\n'),
};
const passportTypes = {
  'node_modules/passport-jwt/index.d.ts': [
    'export declare class Strategy { constructor(options: object, verify?: Function); }',
    'export declare const ExtractJwt: { fromAuthHeaderAsBearerToken(): Function };',
  ].join('\n'),
  'node_modules/passport-local/index.d.ts': 'export declare class Strategy { constructor(options: object); }',
  'node_modules/@nestjs/passport/index.d.ts':
    'export declare function PassportStrategy<T extends new (...args: any[]) => any>(strategy: T): T;',
};
const nestJwtTypes = {
  'node_modules/@nestjs/jwt/index.d.ts': [
    'export declare class JwtModule { static register(options: object): object; }',
    'export declare class JwtService {',
    '  verify(token: string, options?: object): any; verifyAsync(token: string, options?: object): Promise<any>;',
    '}',
  ].join('\n'),
  'node_modules/@nestjs/common/index.d.ts': 'export declare function Module(metadata: object): ClassDecorator;',
};

function summary(findings: Finding[], ruleId: string) {
  return findings
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]);
}

function assertBothWays(source: string, files: Record<string, string>, ruleId: string, expected: [number, boolean][]) {
  const { typed, untyped } = lintBothWays(source, files);
  assert.deepEqual(summary(typed, ruleId), expected);
  assert.deepEqual(summary(untyped, ruleId), expected);
}

test('jwt-decode-for-auth reports jose decodeJwt and fast-jwt decoders that feed the request user', () => {
  const source = [
    "import { decodeJwt, jwtVerify } from 'jose';",
    "import { createDecoder, createVerifier } from 'fast-jwt';",
    'const decode = createDecoder();',
    'const verifyToken = createVerifier({ key: process.env.JWT_KEY });',
    'export function authenticate(req, res, next) {',
    '  req.user = decodeJwt(req.headers.authorization);',
    '  next();',
    '}',
    'export function authenticateFast(req, res, next) {',
    '  req.user = decode(req.headers.authorization);',
    '  next();',
    '}',
    'export function authenticateInline(req, res, next) {',
    '  req.user = createDecoder()(req.headers.authorization);',
    '  next();',
    '}',
    'export async function verifiedFirst(token: string, key: CryptoKey) {',
    '  await jwtVerify(token, key);',
    '  return decodeJwt(token);',
    '}',
    'export function verifiedFast(req, res, next) {',
    '  verifyToken(req.headers.authorization);',
    '  req.user = decode(req.headers.authorization);',
    '  next();',
    '}',
  ].join('\n');
  assertBothWays(source, { ...joseTypes, ...fastJwtTypes }, 'jwt-decode-for-auth', [
    [6, false],
    [10, false],
    [14, false],
  ]);
});

test('jwt-decode-for-auth keeps a browser decodeJwt expiry check quiet', () => {
  const source = [
    "'use client';",
    "import { decodeJwt } from 'jose';",
    'export function canActivate(token: string) {',
    '  const claims = decodeJwt(token);',
    '  if (claims.exp < Date.now() / 1000) return false;',
    '  return true;',
    '}',
  ].join('\n');
  assertBothWays(source, joseTypes, 'jwt-decode-for-auth', []);
});

test('jwt-verify-without-algorithms reports an injected JwtService verify only when its module pins nothing', () => {
  const source = [
    "import { JwtService } from '@nestjs/jwt';",
    'export class TokenService {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  read(token: string) { return this.jwt.verify(token); }',
    '  readAsync(token: string) { return this.jwt.verifyAsync(token, { audience: "api" }); }',
    "  pinned(token: string) { return this.jwt.verify(token, { algorithms: ['HS256'] }); }",
    '}',
    'export class PublicKeyService {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  read(token: string) { return this.jwt.verify(token); }',
    '}',
    'export class PinnedModuleService {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  read(token: string) { return this.jwt.verify(token); }',
    '}',
    'export class UnregisteredService {',
    '  constructor(private readonly jwt: JwtService) {}',
    '  read(token: string) { return this.jwt.verify(token); }',
    '}',
  ].join('\n');
  const files = {
    ...nestJwtTypes,
    'token.module.ts': [
      "import { Module } from '@nestjs/common';",
      "import { JwtModule } from '@nestjs/jwt';",
      "import { TokenService, PublicKeyService, PinnedModuleService } from './main';",
      '@Module({ imports: [JwtModule.register({ secret: process.env.JWT_SECRET })], providers: [TokenService] })',
      'export class TokenModule {}',
      '@Module({ imports: [JwtModule.register({ publicKey: process.env.JWT_PUBLIC_KEY })], providers: [PublicKeyService] })',
      'export class PublicKeyModule {}',
      '@Module({',
      "  imports: [JwtModule.register({ secret: process.env.JWT_SECRET, verifyOptions: { algorithms: ['HS256'] } })],",
      '  providers: [PinnedModuleService],',
      '})',
      'export class PinnedModule {}',
    ].join('\n'),
  };
  assertBothWays(source, files, 'jwt-verify-without-algorithms', [
    [4, true],
    [5, true],
    [10, false],
  ]);
});

test('jwt-verify-without-algorithms reports passport-jwt strategies that pin no algorithms', () => {
  const source = [
    "import { Injectable } from '@nestjs/common';",
    "import { PassportStrategy } from '@nestjs/passport';",
    "import { ExtractJwt, Strategy } from 'passport-jwt';",
    "import { Strategy as LocalStrategy } from 'passport-local';",
    'const jwtFromRequest = ExtractJwt.fromAuthHeaderAsBearerToken();',
    'export const publicKeyStrategy = new Strategy({ jwtFromRequest, secretOrKey: process.env.JWT_PUBLIC_KEY }, done);',
    'export const providerStrategy = new Strategy({ jwtFromRequest, secretOrKeyProvider: lookupKey }, done);',
    "export const pinnedStrategy = new Strategy({ jwtFromRequest, secretOrKey: process.env.JWT_PUBLIC_KEY, algorithms: ['RS256'] }, done);",
    'export const localStrategy = new LocalStrategy({ usernameField: "email" });',
    '@Injectable()',
    'export class JwtStrategy extends PassportStrategy(Strategy) {',
    '  constructor(config: { get(key: string): string }) {',
    "    super({ jwtFromRequest, secretOrKey: config.get('JWT_SECRET') });",
    '  }',
    '}',
    'declare function done(payload: unknown, next: Function): void;',
    'declare function lookupKey(request: unknown, token: string, next: Function): void;',
  ].join('\n');
  assertBothWays(
    source,
    {
      ...passportTypes,
      'node_modules/@nestjs/common/index.d.ts': 'export declare function Injectable(): ClassDecorator;',
    },
    'jwt-verify-without-algorithms',
    [
      [6, false],
      [7, false],
      [13, true],
    ],
  );
});

test('jwt-none-algorithm reports jose UnsecuredJWT and a fast-jwt none signer', () => {
  const source = [
    "import { UnsecuredJWT } from 'jose';",
    "import { createSigner } from 'fast-jwt';",
    "export const issued = new UnsecuredJWT({ sub: '1' }).setIssuedAt().encode();",
    'export const read = (token: string) => UnsecuredJWT.decode(token);',
    "export const signer = createSigner({ algorithm: 'none' });",
    "export const signed = createSigner({ algorithm: 'HS256', key: process.env.JWT_KEY });",
    "export const other = { create: (options: object) => options }.create({ algorithm: 'none' });",
  ].join('\n');
  assertBothWays(source, { ...joseTypes, ...fastJwtTypes }, 'jwt-none-algorithm', [
    [3, false],
    [4, false],
    [5, false],
  ]);
});

test('jwt-none-algorithm keeps UnsecuredJWT in client code quiet', () => {
  const source = [
    "'use client';",
    "import { UnsecuredJWT } from 'jose';",
    "export const preview = new UnsecuredJWT({ sub: '1' }).encode();",
  ].join('\n');
  assertBothWays(source, joseTypes, 'jwt-none-algorithm', []);
});

test('jwt-sign-without-expiry reports a jose SignJWT chain with no setExpirationTime link', () => {
  const source = [
    "import { SignJWT } from 'jose';",
    'export async function issue(user: { id: string }, claims: object, key: CryptoKey, remember: boolean) {',
    "  await new SignJWT({ sub: user.id }).setProtectedHeader({ alg: 'HS256' }).sign(key);",
    "  await new SignJWT(claims).setProtectedHeader({ alg: 'HS256' }).sign(key);",
    "  await new SignJWT({ sub: user.id }).setProtectedHeader({ alg: 'HS256' }).setExpirationTime('2h').sign(key);",
    '  await new SignJWT({ sub: user.id, exp: 1 }).sign(key);',
    "  const builder = new SignJWT({ sub: user.id }).setProtectedHeader({ alg: 'HS256' });",
    "  if (remember) builder.setExpirationTime('30d');",
    '  await builder.sign(key);',
    '  await new SignJWT({ sub: user.id, expiresAt: Date.now() + 60_000 }).sign(key);',
    '}',
  ].join('\n');
  assertBothWays(source, joseTypes, 'jwt-sign-without-expiry', [
    [3, false],
    [4, true],
    [10, false],
  ]);
});

test('jwt-sign-without-expiry reports a fast-jwt signer only when every payload lacks exp', () => {
  const source = [
    "import { createSigner } from 'fast-jwt';",
    'const sign = createSigner({ key: process.env.JWT_KEY });',
    'export const issue = (id: string) => sign({ sub: id });',
    "const timed = createSigner({ key: process.env.JWT_KEY, expiresIn: '15m' });",
    'export const issueTimed = (id: string) => timed({ sub: id });',
    'const claimed = createSigner({ key: process.env.JWT_KEY });',
    'export const issueClaimed = (id: string) => claimed({ sub: id, exp: Date.now() / 1000 + 60 });',
    'export const shared = createSigner({ key: process.env.JWT_KEY });',
    "export const inline = createSigner({ key: process.env.JWT_KEY })({ sub: 'service' });",
    'const custom = createSigner({ key: process.env.JWT_KEY });',
    'export const issueCustom = (id: string) => custom({ sub: id, expiresAt: Date.now() + 60_000 });',
  ].join('\n');
  assertBothWays(source, fastJwtTypes, 'jwt-sign-without-expiry', [
    [2, false],
    [9, false],
    [10, false],
  ]);
});

test('jwt-weak-secret-literal reports fast-jwt keys and passport-jwt secretOrKey literals', () => {
  const source = [
    "import { Injectable } from '@nestjs/common';",
    "import { PassportStrategy } from '@nestjs/passport';",
    "import { ExtractJwt, Strategy } from 'passport-jwt';",
    "import { createSigner, createVerifier } from 'fast-jwt';",
    "export const signer = createSigner({ key: 'secret', expiresIn: '1h' });",
    'export const verifier = createVerifier({ key: process.env.JWT_KEY });',
    'const jwtFromRequest = ExtractJwt.fromAuthHeaderAsBearerToken();',
    "export const weak = new Strategy({ jwtFromRequest, secretOrKey: 'changeme', algorithms: ['HS256'] }, done);",
    "export const strong = new Strategy({ jwtFromRequest, secretOrKey: 'K9#mP2$vL8@xQ5!wR7&zN4*jT6^cB3%yH', algorithms: ['HS256'] }, done);",
    '@Injectable()',
    'export class JwtStrategy extends PassportStrategy(Strategy) {',
    '  constructor() {',
    "    super({ jwtFromRequest, secretOrKey: 'secret', algorithms: ['HS256'] });",
    '  }',
    '}',
    'declare function done(payload: unknown, next: Function): void;',
  ].join('\n');
  const findings = lint(source, {
    ...fastJwtTypes,
    ...passportTypes,
    'node_modules/@nestjs/common/index.d.ts': 'export declare function Injectable(): ClassDecorator;',
  });
  assert.deepEqual(summary(findings, 'jwt-weak-secret-literal'), [
    [5, false],
    [8, false],
    [13, false],
  ]);
});
