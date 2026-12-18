import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const ruleId = 'express-cookie-auth-missing-csrf';
const collect = createAnalyzer([phase5Rules]);

function tiers(source: string) {
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collect(program, sourceFile)
      .filter((finding) => finding.ruleId === ruleId)
      .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
  );
}

const sessionApp = [
  "import express from 'express'; import session from 'express-session'; import passport from 'passport';",
  'const app = express(); app.use(session({ secret: process.env.SECRET! }));',
];

const jwtStrategy = (extraction: string) =>
  `import { Strategy, ExtractJwt } from 'passport-jwt'; passport.use(new Strategy({ jwtFromRequest: ${extraction}, secretOrKey: 'k' }, () => {}));`;

test('a session identity check behind passport with session: false and header-only extraction is immune', () => {
  const source = [
    ...sessionApp,
    jwtStrategy('ExtractJwt.fromExtractors([ExtractJwt.fromAuthHeaderAsBearerToken()])'),
    "import { Strategy as BearerStrategy } from 'passport-http-bearer'; passport.use(new BearerStrategy(() => {}));",
    "app.post('/a', passport.authenticate('jwt', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
    "app.post('/b', passport.authenticate('bearer'), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
    "app.post('/c', (req, res) => { if (!req.session.userId) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.deepEqual(tiers(source), [[7, false]]);
});

test('a header extractor not imported from passport-jwt is not proven header-only', () => {
  const source = [
    ...sessionApp,
    "import { Strategy } from 'passport-jwt'; declare const custom: { fromHeader(name: string): (req: unknown) => string };",
    "passport.use(new Strategy({ jwtFromRequest: custom.fromHeader('jwt'), secretOrKey: 'k' }, () => {}));",
    "app.post('/a', passport.authenticate('jwt', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.equal(tiers(source).length, 1);
});

test('ExtractJwt.fromHeader is header-only only for a literal header other than cookie', () => {
  const route =
    "app.post('/a', passport.authenticate('jwt', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });";
  const withExtraction = (extraction: string) => [...sessionApp, jwtStrategy(extraction), route].join('\n');
  assert.deepEqual(tiers(withExtraction("ExtractJwt.fromHeader('x-token')")), []);
  assert.equal(tiers(withExtraction("ExtractJwt.fromHeader('Cookie')")).length, 1);
  assert.equal(tiers(withExtraction('ExtractJwt.fromHeader(name)')).length, 1);
});

test('a bearer strategy that is not registered from passport-http-bearer is not proven header-only', () => {
  const route =
    "app.post('/a', passport.authenticate('bearer'), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });";
  const custom = [
    ...sessionApp,
    "class CookieStrategy { constructor(verify: () => void) {} } passport.use('bearer', new CookieStrategy(() => {}));",
    route,
  ].join('\n');
  assert.equal(tiers(custom).length, 1);
  assert.equal(tiers([...sessionApp, route].join('\n')).length, 1);
});

test('passport with a session is not immune', () => {
  const source = [
    ...sessionApp,
    "app.post('/a', passport.authenticate('local'), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.deepEqual(tiers(source), [[3, true]]);
});

test('a cookie credential read in the handler is reported even after passport with session: false', () => {
  const source = [
    "import express from 'express'; import cookies from 'cookie-parser'; import passport from 'passport';",
    'const app = express(); app.use(cookies());',
    "app.post('/a', passport.authenticate('jwt', { session: false }), (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.deepEqual(tiers(source), [[3, false]]);
});

test('a cookie credential read with no cookie middleware modeled is not reported', () => {
  const source = [
    "import express from 'express';",
    'const app = express();',
    "app.post('/a', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.deepEqual(tiers(source), []);
});

test('passport jwt with session: false is still a finding when the token can come from a cookie', () => {
  for (const extraction of [
    'ExtractJwt.fromExtractors([(req) => req.cookies.jwt, ExtractJwt.fromAuthHeaderAsBearerToken()])',
    '(req) => req.signedCookies.token',
    'cookieExtractor',
  ]) {
    const source = [
      ...sessionApp,
      jwtStrategy(extraction),
      'declare const cookieExtractor: (req: unknown) => string;',
      "app.post('/a', passport.authenticate('jwt', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
    ].join('\n');
    assert.equal(tiers(source).length, 1, extraction);
  }
});

test('passport jwt with session: false and no visible extraction is not immune', () => {
  const source = [
    ...sessionApp,
    "app.post('/a', passport.authenticate('jwt', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.equal(tiers(source).length, 1);
});

test('a custom passport strategy with session: false is not immune when nothing shows it ignores cookies', () => {
  const source = [
    ...sessionApp,
    "app.post('/a', passport.authenticate('cookie-auth', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
    "app.post('/b', passport.authenticate('local', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.deepEqual(tiers(source), [[3, true]]);
});

test('header-only passport-jwt extraction does not make a custom sessionless strategy cookie-free', () => {
  const source = [
    ...sessionApp,
    jwtStrategy('ExtractJwt.fromExtractors([ExtractJwt.fromAuthHeaderAsBearerToken()])'),
    "app.post('/a', passport.authenticate('cookie-auth', { session: false }), (req, res) => { if (!req.user) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.equal(tiers(source).length, 1);
});
