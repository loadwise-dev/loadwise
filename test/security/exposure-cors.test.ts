import { test } from 'node:test';
import assert from 'node:assert/strict';
import { defaultFindingsOf } from './exposure-helpers.js';

const ruleId = 'cors-credentials-any-origin';
const corsImport = "import cors from 'cors';\ndeclare const app: any;\n";

test('some must positively match the entry against the reflected origin', () => {
  const cases: [string, number][] = [
    ['entry => entry === origin', 0],
    ['function (entry) { return origin === entry; }', 0],
    ['entry => entry.test(origin)', 0],
    ['entry => entry !== origin', 1],
    ['entry => entry === origin || true', 1],
    ['origin => origin === origin', 1],
    ['async entry => entry === origin', 1],
  ];
  for (const [callback, expected] of cases) {
    const source = [
      'declare const allowed: any[];',
      'function handler(req: any, res: any) {',
      '  const origin = req.headers.origin;',
      `  if (!allowed.some(${callback})) return;`,
      "  res.setHeader('Access-Control-Allow-Origin', origin);",
      "  res.setHeader('Access-Control-Allow-Credentials', 'true');",
      '}',
    ].join('\n');
    assert.equal(defaultFindingsOf(ruleId, source).length, expected, callback);
  }
});

test('credentials with a wildcard, true, match-everything or always-allow origin are reported', () => {
  const origins = [
    "'*'",
    'true',
    '/.*/',
    '(origin, done) => done(null, true)',
    '(origin, done) => { done(null, origin); }',
    '(origin, done) => { return done(null, true); }',
  ];
  for (const origin of origins) {
    const source = `${corsImport}app.use(cors({ origin: ${origin}, credentials: true }));`;
    assert.equal(defaultFindingsOf(ruleId, source).length, 1, origin);
  }
});

test('the other entry points are reported too', () => {
  const options = '{ origin: true, credentials: true }';
  const sources = [
    `declare const app: any;\napp.enableCors(${options});`,
    `declare const app: any; declare const NestFactory: any; declare const AppModule: any;\nNestFactory.create(AppModule, { cors: ${options} });`,
    `import fastifyCors from '@fastify/cors';\ndeclare const app: any;\napp.register(fastifyCors, ${options});`,
    `declare class Server { constructor(http: unknown, options: unknown); }\nnew Server({}, { cors: ${options} });`,
    `import koaCors from '@koa/cors';\ndeclare const app: any;\napp.use(koaCors(${options}));`,
    `import cors from 'cors';\nconst options = ${options};\ndeclare const app: any;\napp.use(cors(options));`,
  ];
  for (const source of sources) assert.equal(defaultFindingsOf(ruleId, source).length, 1, source);
});

test('credentials are quiet only inside a proven development branch', () => {
  const guarded = [
    "if (process.env.NODE_ENV === 'development') {",
    '  app.use(cors({ origin: true, credentials: true }));',
    '} else {',
    "  app.use(cors({ origin: 'https://app.example.com', credentials: true }));",
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, corsImport + guarded).length, 0);
  const deployed = guarded.replace("'https://app.example.com'", 'true');
  assert.deepEqual(
    defaultFindingsOf(ruleId, corsImport + deployed).map(({ line }) => line),
    [6],
  );
  const unknownModes = [
    "process.env.NODE_ENV !== 'production'",
    "!process.env.NODE_ENV || process.env.NODE_ENV === 'development'",
    'isDev',
  ];
  for (const condition of unknownModes) {
    const source = corsImport + guarded.replace("process.env.NODE_ENV === 'development'", condition);
    assert.deepEqual(
      defaultFindingsOf(ruleId, source).map(({ line }) => line),
      [4],
      condition,
    );
  }
});

test('a local const development flag proves development only through its initializer', () => {
  const flagged = (initializer: string, condition = 'isDev') =>
    corsImport +
    [
      `const isDev = ${initializer};`,
      `if (${condition}) app.use(cors({ origin: true, credentials: true }));`,
      "else app.use(cors({ origin: 'https://app.example.com', credentials: true }));",
    ].join('\n');
  const development = "process.env.NODE_ENV === 'development'";
  assert.equal(defaultFindingsOf(ruleId, flagged(development)).length, 0);
  assert.equal(defaultFindingsOf(ruleId, flagged(`(${development})`, '!!isDev')).length, 0);
  for (const source of [
    flagged("process.env.NODE_ENV !== 'production'"),
    flagged(development, '!isDev'),
    flagged(`!(${development})`),
    corsImport.replace('declare const app', 'declare let isDev: boolean;\ndeclare const app') +
      ['if (isDev) app.use(cors({ origin: true, credentials: true }));'].join('\n'),
    `import { isDev } from './mode';\n${corsImport}if (isDev) app.use(cors({ origin: true, credentials: true }));`,
  ]) {
    assert.equal(defaultFindingsOf(ruleId, source).length, 1, source);
  }
});

test('options declared inside a development branch stay quiet when used through a callback', () => {
  const declaration = [
    '  const options = { origin: true, credentials: true };',
    '  app.use((req: any, res: any, next: any) => cors(options)(req, res, next));',
  ];
  const guarded = ["if (process.env.NODE_ENV === 'development') {", ...declaration, '}'].join('\n');
  assert.equal(defaultFindingsOf(ruleId, corsImport + guarded).length, 0);
  const unguarded = ['{', ...declaration, '}'].join('\n');
  assert.deepEqual(
    defaultFindingsOf(ruleId, corsImport + unguarded).map(({ line }) => line),
    [4],
  );
});

test('a loose-equality development guard stays quiet while other environments are reported', () => {
  const guarded = (condition: string) =>
    corsImport + [`if (${condition}) {`, '  app.use(cors({ origin: true, credentials: true }));', '}'].join('\n');
  assert.equal(defaultFindingsOf(ruleId, guarded("process.env.NODE_ENV == 'development'")).length, 0);
  assert.equal(defaultFindingsOf(ruleId, guarded("'development' == process.env.NODE_ENV")).length, 0);
  assert.deepEqual(
    defaultFindingsOf(ruleId, guarded("process.env.NODE_ENV != 'development'")).map(({ line }) => line),
    [4],
  );
  assert.deepEqual(
    defaultFindingsOf(ruleId, guarded("process.env.NODE_ENV == 'production'")).map(({ line }) => line),
    [4],
  );
});

test('a manual response policy is quiet only after an explicit development guard', () => {
  const source = [
    'export function setup(req: any, res: any) {',
    "  if (process.env.NODE_ENV !== 'development') return;",
    "  res.header('Access-Control-Allow-Origin', req.headers.origin);",
    "  res.header('Access-Control-Allow-Credentials', 'true');",
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 0);
  const shadowed = source.replace('res: any', 'res: any, process: { env: { NODE_ENV: string } }');
  assert.deepEqual(
    defaultFindingsOf(ruleId, shadowed).map(({ line }) => line),
    [3],
  );
});

test('a manual origin echo with credentials in the same function is reported', () => {
  const source = [
    'export function allow(req: any, res: any) {',
    "  res.setHeader('Access-Control-Allow-Origin', req.headers.origin);",
    "  res.setHeader('Access-Control-Allow-Credentials', 'true');",
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 1);
  const bracket = source.replace('req.headers.origin', "req.headers['origin']");
  assert.equal(defaultFindingsOf(ruleId, bracket).length, 1);
});

test('listed origins, config values, a public wildcard and unrelated options are clean', () => {
  const clean = [
    "app.use(cors({ origin: 'https://app.example.com', credentials: true }));",
    "app.use(cors({ origin: ['https://a.example.com'], credentials: true }));",
    'app.use(cors({ origin: process.env.WEB_ORIGIN, credentials: true }));',
    "app.use(cors({ origin: '*' }));",
    "app.use(cors({ origin: '*', credentials: false }));",
    'app.use(cors({ origin: true }));',
    'app.use(cors({ origin: true, credentials: enabled }));',
    'app.use(cors({ origin: (origin, done) => done(null, allowed.includes(origin)), credentials: true }));',
    "app.use(cors({ origin: (origin, done) => { if (allowed.includes(origin)) return done(null, true); done(new Error('no')); }, credentials: true }));",
    'app.use(cors({ origin: /example[.]com$/, credentials: true }));',
    'app.use(cors({ ...base, credentials: true }));',
    'app.use(cors());',
  ];
  for (const line of clean) {
    const source = `${corsImport}declare const allowed: string[]; declare const enabled: boolean; declare const base: object;\n${line}`;
    assert.equal(defaultFindingsOf(ruleId, source).length, 0, line);
  }
  assert.equal(
    defaultFindingsOf(ruleId, "declare function cors(o: object): void;\ncors({ origin: '*', credentials: true });")
      .length,
    0,
  );
});

test('manual CORS headers follow destructured origins and distinguish string search from allowlists', () => {
  function count(binding: string, list?: string) {
    const source = [
      'export function allow(req: any, res: any) {',
      binding,
      list ? `if (!${list}.includes(origin)) return;` : '',
      "res.setHeader('Access-Control-Allow-Origin', origin);",
      "res.setHeader('Access-Control-Allow-Credentials', 'true');",
      '}',
    ].join('\n');
    return defaultFindingsOf(ruleId, source).length;
  }
  const destructured = 'const { origin } = req.headers;';
  assert.equal(count(destructured), 1);
  assert.equal(count('const { origin } = config;'), 0);
  assert.equal(count(destructured, "['https://app.example']"), 0);
  assert.equal(count('const origin = req.headers.origin;', "'https://app.example,https://other.example'"), 1);
  assert.equal(count(destructured + " const allowed = 'https://app.example,https://other.example';", 'allowed'), 1);
});

test('a manual origin echo without credentials, or from another source, is clean', () => {
  const withoutCredentials = [
    'export function allow(req: any, res: any) {',
    "  res.setHeader('Access-Control-Allow-Origin', req.headers.origin);",
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, withoutCredentials).length, 0);
  const fixedOrigin = [
    'export function allow(res: any) {',
    "  res.setHeader('Access-Control-Allow-Origin', 'https://app.example.com');",
    "  res.setHeader('Access-Control-Allow-Credentials', 'true');",
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, fixedOrigin).length, 0);
});
