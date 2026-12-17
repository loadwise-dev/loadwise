// The security checker must report the same findings under the TypeScript 7 native engine and the
// JS engine.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import type { TestContext } from 'node:test';
import type { Node } from 'typescript';
import { ts } from '../../lib/shared/analysis/compiler.js';
import type { SourceAnalyzer } from '../../lib/performance/types/source-analyzer.js';
import type { Finding } from '../../lib/shared/types.js';
import { analyzer } from '../../lib/security/cli.js';
import { analyzeNative } from '../../lib/performance/engine/native.js';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const [nodeMajor, nodeMinor] = process.versions.node.split('.').map(Number);
let nativeSkip = nodeMajor < 22 || (nodeMajor === 22 && nodeMinor < 13) ? 'native requires Node 22.13+' : false;
try {
  if (!nativeSkip) {
    executable();
  }
} catch {
  nativeSkip = 'optional native compiler is absent';
}

interface ParityReport {
  findings: Finding[];
  skippedFiles?: unknown;
  scannedFiles?: number;
  engine?: string;
}

const files: Record<string, string> = {
  'tsconfig.json': JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', strict: true, esModuleInterop: true },
    files: ['app.ts', 'helper.ts'],
  }),
  // The sink sits behind a helper, so the finding needs the interprocedural summary.
  'helper.ts': [
    "import { exec } from 'node:child_process';",
    'export function runTool(argument: string) {',
    '  exec(`tool ${argument}`);',
    '}',
  ].join('\n'),
  // Lines 13 and 14 reach the sink through a type assertion, which the binding helpers strip.
  'app.ts': [
    "import express from 'express';",
    "import { exec } from 'node:child_process';",
    "import { runTool } from './helper';",
    '',
    "const API_KEY = 'sk_live_4eC39HqLyjWDarjtT1zdp7dc';",
    'const app = express();',
    '',
    "app.get('/direct', (req, res) => {",
    '  exec(`ls ${req.query.dir}`);',
    "  res.send('ok');",
    '});',
    "app.get('/asserted', (req, res) => {",
    '  exec(`ls ${req.query.dir as string}`);',
    '  exec(`ls ${<any>req.query.other}`);',
    "  res.send('ok');",
    '});',
    "app.get('/helper', (req, res) => {",
    '  runTool(req.query.name as string);',
    '  res.send(API_KEY);',
    '});',
  ].join('\n'),
};

function makeProject(context: TestContext, projectFiles = files) {
  return optedInProject(context, projectFiles, { isolate: false, prefix: 'loadwise-sec-native-parity-' });
}

const keyOf = (finding: Finding) => `${finding.ruleId}:${path.basename(finding.file ?? '')}:${finding.line}`;
const keysOf = (result: ParityReport) => result.findings.map(keyOf).sort();

function runCli(directory: string, engine: string, extraArgs: string[] = []) {
  const run = spawnSync(
    process.execPath,
    [bin, 'sec', '-p', 'tsconfig.json', '--engine', engine, '--json', ...extraArgs],
    {
      cwd: directory,
      encoding: 'utf8',
    },
  );
  const { stdout } = run;
  const result: ParityReport = JSON.parse(stdout.slice(stdout.indexOf('{'), stdout.lastIndexOf('}') + 1));
  return { result, stderr: run.stderr };
}

test('sec --engine native reports the JS engine findings', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context);
  const js = runCli(directory, 'js');
  const native = runCli(directory, 'native');
  assert.match(native.stderr, /native engine coverage can differ/);
  assert.doesNotMatch(native.stderr, /cross-file taint through JavaScript constructor functions/);
  assert.equal(native.result.skippedFiles, undefined);
  assert.equal(native.result.engine, 'native');
  assert.equal(js.result.engine, 'js');
  assert.deepEqual(keysOf(native.result), keysOf(js.result));
  const expected = [
    'command-injection:app.ts:9',
    'command-injection:app.ts:13',
    'command-injection:app.ts:14',
    'command-injection:helper.ts:3',
    'hardcoded-secret:app.ts:5',
  ];
  for (const key of expected) assert.ok(keysOf(js.result).includes(key), `JS engine lacks ${key}`);
});

for (const engine of ['js', 'native']) {
  test(
    `VM review uses imported module bindings (${engine})`,
    { skip: engine === 'native' && nativeSkip },
    (context) => {
      const root = makeProject(context, {
        'tsconfig.json': JSON.stringify({
          files: ['runner.cts', 'namespace.mts', 'vm.d.ts'],
          compilerOptions: { types: [], module: 'nodenext' },
        }),
        'vm.d.ts': [
          "declare module 'node:vm' {",
          '  export class Script {',
          '    constructor(code: string);',
          '    runInNewContext(context: object): unknown;',
          '  }',
          '  export function runInNewContext(code: string): unknown;',
          '}',
        ].join('\n'),
        'namespace.mts': [
          "import * as runtime from 'node:vm';",
          'runtime.runInNewContext = (value: string) => value;',
          'runtime.runInNewContext(opaqueCode);',
        ].join('\n'),
        'runner.cts': [
          "import * as runtime from 'node:vm';",
          "import { Script as RuntimeScript } from 'node:vm';",
          "import * as secondary from 'vm2';",
          "const inertCode = '1 + 1';",
          "runtime['runInNewContext'](inertCode, {});",
          'export function inspect(unknownCode: string) {',
          "  runtime['runInThisContext'](unknownCode);",
          '  new RuntimeScript(unknownCode);',
          '}',
          "new secondary['NodeVM']({});",
          'const vm = { runInNewContext(value: string, options: object) { return { value, options }; } };',
          "vm.runInNewContext('1 + 1', {});",
          'const precompiled: RuntimeScript = new RuntimeScript(inertCode);',
          'precompiled.runInNewContext({});',
          'runtime.runInNewContext(inertCode);',
          "require('node:vm').runInNewContext(opaqueCode);",
          "const commonJsVm = require('node:vm');",
          'const originalMember = commonJsVm.runInNewContext;',
          'commonJsVm.runInNewContext(opaqueCode);',
          "commonJsVm['runInNewContext'] = (value: string) => value;",
          'commonJsVm.runInNewContext(opaqueCode);',
          'commonJsVm.runInNewContext = originalMember;',
          "const deferredVm = require('node:vm');",
          'function inspectBeforeReplacement(value: string) { return deferredVm.runInNewContext(value); }',
          'inspectBeforeReplacement(opaqueCode);',
          'deferredVm.runInNewContext = (value: string) => value;',
          "const restoredVm = require('node:vm');",
          'restoredVm.runInNewContext = originalMember;',
          'restoredVm.runInNewContext = (value: string) => value;',
          'if (shouldRestore) restoredVm.runInNewContext = originalMember;',
          'restoredVm.runInNewContext(opaqueCode);',
          'export function inspectAfterLocalReplacement(value: string) {',
          "  const localVm = require('node:vm');",
          '  localVm.runInNewContext = (input: string) => input;',
          '  return localVm.runInNewContext(value);',
          '}',
          "const sourceVm = require('node:vm');",
          'const aliasedVm = sourceVm;',
          'aliasedVm.runInNewContext = (value: string) => value;',
          'aliasedVm.runInNewContext(opaqueCode);',
        ].join('\n'),
      });

      const { result } = runCli(root, engine, ['--include-contextual']);
      const findings = result.findings.filter((finding) => finding.ruleId === 'vm-sandbox-escape');
      assert.deepEqual(
        findings.map((finding) => [path.basename(finding.file ?? ''), finding.line, Boolean(finding.contextualReason)]),
        [
          ['namespace.mts', 3, true],
          ['runner.cts', 7, true],
          ['runner.cts', 8, true],
          ['runner.cts', 10, false],
          ['runner.cts', 16, true],
          ['runner.cts', 19, true],
          ['runner.cts', 24, true],
          ['runner.cts', 31, true],
        ],
        engine,
      );
    },
  );
}

// The rules bind to one compiler per process, so the JS engine runs in a child process of its own.
const jsEngineScript = `
  import { analyzer } from './lib/security/cli.js';
  import { analyzeSources } from './lib/performance/projects.js';
  const { findings } = analyzeSources({ files: [process.argv[1]], analyzers: [analyzer] });
  process.stdout.write(JSON.stringify(findings));
`;

test('analyzeNative with the security analyzer matches analyzeSources', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context);
  const file = path.join(directory, 'helper.ts');
  const nativeResult = analyzeNative({ files: [file], fallback: true, analyzers: [analyzer] });
  if (nativeResult.fallback) return context.skip(`native engine fell back: ${nativeResult.reason ?? 'unavailable'}`);
  const jsRun = spawnSync(process.execPath, ['--input-type=module', '-e', jsEngineScript, file], {
    cwd: packagePath('dist'),
    encoding: 'utf8',
  });
  const jsFindings: Finding[] = JSON.parse(jsRun.stdout);
  const jsKeys = jsFindings.map(keyOf).sort();
  assert.deepEqual(nativeResult.skippedFiles ?? [], []);
  assert.deepEqual(keysOf(nativeResult), jsKeys);
  assert.ok(jsKeys.some((key: string) => key.startsWith('command-injection:')));
});

test(
  'sec with the default engine uses the JS engine and says nothing about native',
  { skip: nativeSkip },
  (context) => {
    const directory = makeProject(context);
    const auto = runCli(directory, 'auto');
    assert.doesNotMatch(auto.stderr, /native engine coverage can differ/);
    assert.equal(auto.result.engine, 'js');
    assert.deepEqual(keysOf(auto.result), keysOf(runCli(directory, 'js').result));
  },
);

test('native scans a file whose call signature is declared in the same file', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context);
  fs.writeFileSync(
    path.join(directory, 'signature.ts'),
    'export async function load(db: { find(): Promise<string[]> }) { return db.find(); }',
  );
  const run = spawnSync(process.execPath, [bin, 'sec', 'signature.ts', '--engine', 'native', '--json'], {
    cwd: directory,
    encoding: 'utf8',
  });
  const { stdout } = run;
  const result: ParityReport = JSON.parse(stdout.slice(stdout.indexOf('{'), stdout.lastIndexOf('}') + 1));
  assert.equal(result.skippedFiles, undefined, run.stderr);
  assert.equal(result.scannedFiles, 1);
});

// The OWASP NodeGoat shape: a JavaScript constructor function's `this.find = ...` method, called on
// an instance in another file. TypeScript 7 does not type JavaScript constructor functions, so the
// call has no signature there.
const constructorFiles: Record<string, string> = {
  'tsconfig.json': JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', allowJs: true, strict: true, esModuleInterop: true },
    files: ['user-dao.js', 'allocations-dao.js', 'routes.js'],
  }),
  'user-dao.js': [
    'function UserDAO(db) {',
    "  const users = db.collection('users');",
    '  this.findByName = function (userName, callback) {',
    '    users.findOne({ userName: userName }, callback);',
    '  };',
    '}',
    'module.exports = { UserDAO };',
  ].join('\n'),
  'allocations-dao.js': [
    'const AllocationsDAO = function (db) {',
    "  const allocations = db.collection('allocations');",
    '  this.above = (threshold, callback) => {',
    '    allocations.find({ $where: `this.stocks > ${threshold}` }, callback);',
    '  };',
    '};',
    'module.exports.AllocationsDAO = AllocationsDAO;',
  ].join('\n'),
  'routes.js': [
    "const { UserDAO } = require('./user-dao');",
    "const AllocationsDAO = require('./allocations-dao').AllocationsDAO;",
    'function Handler(db) {',
    '  const userDAO = new UserDAO(db);',
    '  const allocationsDAO = new AllocationsDAO(db);',
    '  this.login = (req, res) => userDAO.findByName(req.body.userName, () => res.end());',
    '  this.allocations = (req, res) => allocationsDAO.above(req.query.threshold, () => res.end());',
    '}',
    'module.exports = Handler;',
  ].join('\n'),
};

test('native traces request data into JavaScript constructor function methods', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context, constructorFiles);
  const js = runCli(directory, 'js');
  const native = runCli(directory, 'native');
  assert.deepEqual(keysOf(native.result), keysOf(js.result));
  for (const key of ['nosql-operator-injection:user-dao.js:4', 'nosql-operator-injection:allocations-dao.js:4'])
    assert.ok(keysOf(native.result).includes(key), `native engine lacks ${key}`);
});

const express = "import express from 'express';\nconst app = express();\ndeclare const handler: any;\n";
const rateLimitFiles: Record<string, string> = {
  'tsconfig.json': JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', strict: true, esModuleInterop: true },
    files: ['limits.ts', 'applied.ts', 'other-router.ts', 'connected.ts', 'bare.ts'],
  }),
  'limits.ts': "import rateLimit from 'express-rate-limit';\nexport const loginLimiter = rateLimit({ max: 5 });",
  // Accepted: the route's own app applies the limiter.
  'applied.ts': `${express}import { loginLimiter } from './limits';
app.use(loginLimiter);
app.post('/login', handler);`,
  // Contextual: the limiter is applied to a different router in the same file.
  'other-router.ts': `${express}import { loginLimiter } from './limits';
const admin = express.Router();
admin.use(loginLimiter);
app.use('/admin', admin);
app.post('/login', handler);`,
  // Contextual: a limiter module is imported but not shown applied.
  'connected.ts': `${express}import { loginLimiter } from './limits';
void loginLimiter;
app.post('/login', handler);`,
  'bare.ts': `${express}app.post('/signup', handler);`,
  // The rule is hidden by default; opting in keeps bare.ts a default finding so the parity check sees both tiers.
  'loadwise.config.json': JSON.stringify({ rules: { 'auth-route-without-rate-limit': 'warn' } }),
};

const reasonKeysOf = (result: ParityReport) =>
  result.findings
    .map((finding: Finding) => `${keyOf(finding)}:${finding.contextualReason ? 'contextual' : 'default'}`)
    .sort();

test('native decides rate limits on auth routes as the JS engine does', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context, rateLimitFiles);
  const js = runCli(directory, 'js', ['--include-contextual']);
  const native = runCli(directory, 'native', ['--include-contextual']);
  const nativeKeys = reasonKeysOf(native.result).filter((key) => key.startsWith('auth-route-without-rate-limit:'));
  assert.deepEqual(
    nativeKeys,
    reasonKeysOf(js.result).filter((key) => key.startsWith('auth-route-without-rate-limit:')),
  );
  assert.deepEqual(nativeKeys, [
    'auth-route-without-rate-limit:bare.ts:4:default',
    'auth-route-without-rate-limit:connected.ts:6:contextual',
    'auth-route-without-rate-limit:other-router.ts:8:contextual',
  ]);
});

test(
  'native recognizes JWT callbacks and Math.random bindings as the JS engine does',
  { skip: nativeSkip },
  (context) => {
    const directory = makeProject(context, {
      'tsconfig.json': JSON.stringify({
        compilerOptions: { target: 'ES2022', strict: true },
        files: ['app.ts', 'jsonwebtoken.d.ts'],
      }),
      'jsonwebtoken.d.ts':
        'declare module "jsonwebtoken" { export default class Jwt { static verify(value: string, key: string, options?: object): unknown; } }',
      'app.ts': [
        "import jwt from 'jsonwebtoken';",
        'function onVerified(result: unknown) {}',
        'export function check(value: string, key: string, callback: object) {',
        '  jwt.verify(value, key, onVerified);',
        '  jwt.verify(value, key, { algorithms: undefined });',
        '  jwt.verify(value, key, callback);',
        '}',
        'const { random: sample } = Math;',
        'export const sessionToken = sample();',
        'export const bracketToken = Math["random"]();',
        'export function preview(Math: { random(): number }) { return { previewToken: Math.random() }; }',
        'export function configure(value: string, key: string, customize: (options: object) => void) {',
        '  const isolated = { audience: "api" };',
        '  jwt.verify(value, key, isolated);',
        '  const shared = { audience: "api" };',
        '  customize(shared);',
        '  jwt.verify(value, key, shared);',
        '}',
        'let pick = Math.random;',
        'pick = () => 4;',
        'export const configuredToken = pick();',
      ].join('\n'),
    });
    const authKeys = (report: ParityReport) =>
      keysOf(report).filter((key) => /^(?:jwt-verify-without-algorithms|insecure-random-for-secret):/.test(key));
    const js = runCli(directory, 'js', ['--include-contextual']);
    const native = runCli(directory, 'native', ['--include-contextual']);
    assert.equal(native.result.skippedFiles, undefined);
    const expected = [
      'insecure-random-for-secret:app.ts:10',
      'insecure-random-for-secret:app.ts:9',
      'jwt-verify-without-algorithms:app.ts:14',
      'jwt-verify-without-algorithms:app.ts:4',
      'jwt-verify-without-algorithms:app.ts:5',
    ];
    assert.deepEqual(authKeys(js.result), expected);
    assert.deepEqual(authKeys(native.result), expected);
    const authIds = (report: ParityReport) =>
      report.findings
        .filter(({ ruleId }) => ruleId === 'insecure-random-for-secret' || ruleId === 'jwt-verify-without-algorithms')
        .map(({ id }) => id)
        .sort();
    assert.deepEqual(authIds(native.result), authIds(js.result));
  },
);

test('native preserves TLS option order and local caller binding identity', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', strict: true }, files: ['options.ts'] }),
    'options.ts': [
      'const defaults = { rejectUnauthorized: false };',
      'export const options = { ...defaults, rejectUnauthorized: true };',
      'export const shared = { strictSSL: false };',
      'export function forward(globalThis: { eval(text: string): string }, text: string) {',
      '  return globalThis["eval"](text);',
      '}',
      'export function caller(settings: { ignoreHTTPSErrors?: boolean }) {',
      '  const positive = settings.ignoreHTTPSErrors ? { strictSSL: false } : {};',
      '  const opposite = settings.ignoreHTTPSErrors ? {} : { strictSSL: false };',
      '  return [positive, opposite];',
      '}',
      'export function aliased(settings: { ignoreHTTPSErrors?: boolean }) {',
      '  const internal = settings;',
      '  internal.ignoreHTTPSErrors = true;',
      '  return settings.ignoreHTTPSErrors ? { strictSSL: false } : {};',
      '}',
    ].join('\n'),
  });
  const js = runCli(directory, 'js', ['--include-contextual']);
  const native = runCli(directory, 'native', ['--include-contextual']);
  const relevantKeys = (report: ParityReport) =>
    reasonKeysOf(report).filter(
      (key) => key.startsWith('tls-verification-disabled:') || key.startsWith('code-injection:'),
    );
  assert.deepEqual(relevantKeys(js.result), [
    'tls-verification-disabled:options.ts:15:default',
    'tls-verification-disabled:options.ts:3:default',
    'tls-verification-disabled:options.ts:8:contextual',
    'tls-verification-disabled:options.ts:9:default',
  ]);
  assert.deepEqual(relevantKeys(native.result), relevantKeys(js.result));
});

test('native recognizes global evaluator bindings with finite arithmetic inputs', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', lib: ['ES2022', 'DOM'], strict: true },
      files: ['arithmetic.ts'],
    }),
    'arithmetic.ts': [
      'type Arithmetic = "1 + 1" | "2 + 2";',
      'export function globalMember(expression: Arithmetic) {',
      '  return globalThis.eval(expression);',
      '}',
      'export function browserMember(expression: Arithmetic) {',
      '  return window["eval"](expression);',
      '}',
      'export function sequenceMember(expression: Arithmetic) {',
      '  return (void 0, eval)(expression);',
      '}',
    ].join('\n'),
  });
  const js = runCli(directory, 'js', ['--include-contextual']);
  const native = runCli(directory, 'native', ['--include-contextual']);
  const evaluatorFindings = (report: ParityReport) =>
    reasonKeysOf(report).filter((key) => key.startsWith('code-injection:'));
  assert.deepEqual(evaluatorFindings(js.result), [
    'code-injection:arithmetic.ts:3:contextual',
    'code-injection:arithmetic.ts:6:contextual',
    'code-injection:arithmetic.ts:9:contextual',
  ]);
  assert.deepEqual(evaluatorFindings(native.result), evaluatorFindings(js.result));
});

// The native parser folds JSDoc into the tree for JavaScript files; a bare untyped base stays reported in
// JavaScript, as in the JS engine.
test(
  'knex member on a JSDoc-typed JavaScript base stays quiet under native (bare untyped base reports)',
  {
    skip: nativeSkip,
  },
  (context) => {
    const directory = makeProject(context, {
      'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, target: 'ES2022' }, files: ['store.js'] }),
      'store.js': [
        '/** @param {any} db */',
        'function typedParam(db, value) { db.knex.raw("select " + value); }',
        'function untyped(db, value) { db.knex.raw("select " + value); }',
        'function asserted(db, value) { (/** @type {any} */ (db)).knex.raw("select " + value); }',
        'function typedVariable(value) {',
        '  /** @type {any} */',
        '  const db = globalThis.db;',
        '  db.knex.raw("select " + value);',
        '}',
        'function plainCast(db, value) { /** @type {any} */ (db).knex.raw("select " + value); }',
        '/** @param {any} dependencies */',
        'function destructured({ db }, value) { db.knex.raw("select " + value); }',
        '/** @param {any} db */',
        'const arrow = (db, value) => db.knex.raw("select " + value);',
        '/** @param {any} db */',
        'export const exported = function (db, value) { db.knex.raw("select " + value); };',
        'const holder = {',
        '  /** @param {any} db */',
        '  method: (db, value) => db.knex.raw("select " + value),',
        '};',
        'function plainParens(db, value) { (db).knex.raw("select " + value); }',
        'function bareDestructured({ db }, value) { db.knex.raw("select " + value); }',
        'const bareArrow = (db, value) => db.knex.raw("select " + value);',
      ].join('\n'),
    });
    const lines = (report: ParityReport) =>
      report.findings.filter(({ ruleId }) => ruleId === 'knex-raw-dynamic-text').map(({ line }) => line);
    assert.deepEqual(lines(runCli(directory, 'js', ['--include-contextual']).result), [3, 21, 22, 23]);
    assert.deepEqual(lines(runCli(directory, 'native', ['--include-contextual']).result), [3, 21, 22, 23]);
  },
);

// Return-statement hosts, untyped `@param` tags that still hold a position, and comments inside a parameter
// list must not change which parameters count as annotated; bare equivalents keep reporting.
test(
  'knex member JSDoc edge cases (return arrow, untyped tag position, parameter comment) match across engines',
  {
    skip: nativeSkip,
  },
  (context) => {
    const directory = makeProject(context, {
      'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, target: 'ES2022' }, files: ['edge.js'] }),
      'edge.js': [
        'function returnArrow() {',
        '  /** @param {any} db */',
        '  return (db, value) => db.knex.raw("select " + value);',
        '}',
        'function returnBare() {',
        '  return (db, value) => db.knex.raw("select " + value);',
        '}',
        '/** @param ignored @param {any} dependencies */',
        'function skippedTag(ignored, { db }, value) { db.knex.raw("select " + value); }',
        '/** @param {any} db */',
        'function commented(/* dependency */ db, value) { db.knex.raw("select " + value); }',
        'function commentedBare(/* dependency */ db, value) { db.knex.raw("select " + value); }',
      ].join('\n'),
    });
    const lines = (report: ParityReport) =>
      report.findings.filter(({ ruleId }) => ruleId === 'knex-raw-dynamic-text').map(({ line }) => line);
    assert.deepEqual(lines(runCli(directory, 'js', ['--include-contextual']).result), [6, 12]);
    assert.deepEqual(lines(runCli(directory, 'native', ['--include-contextual']).result), [6, 12]);
  },
);

const knexLocations = (report: ParityReport) =>
  report.findings
    .filter(({ ruleId }) => ruleId === 'knex-raw-dynamic-text')
    .map(({ file, line }) => `${path.basename(file ?? '')}:${line}`)
    .sort();

// Only the parameter or variable a JSDoc tag types counts as annotated; comments that are not JSDoc, tags in
// prose and tags in another declaration's block do not.
test('knex member JSDoc tag placement matches across engines', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { allowJs: true, target: 'ES2022' },
      files: ['tags.js', 'typed.ts'],
    }),
    'tags.js': [
      '/** @param {string} value */',
      'function partial(db, value) { db.knex.raw("select " + value); }',
      '/* @param {any} db */',
      'function plainComment(db, value) { db.knex.raw("select " + value); }',
      'function sameLine(db, value) { /** @type {any} */',
      '  db.knex.raw("select " + value); }',
      '/** @param {any} db */',
      '/** @param {string} value */',
      'function lastBlock(db, value) { db.knex.raw("select " + value); }',
      '/**',
      ' * @callback Handler',
      ' * @param {any} db',
      ' */',
      'function callbackBlock(db, value) { db.knex.raw("select " + value); }',
      'function satisfied(db, value) { /** @satisfies {any} */ (db).knex.raw("select " + value); }',
      '/** Pass `@param {any} db` to run it. */',
      'function prose(db, value) { db.knex.raw("select " + value); }',
      '/**',
      ' * @param {string} db',
      ' * @param {any} db',
      ' */',
      'function duplicate(db, value) { db.knex.raw("select " + value); }',
    ].join('\n'),
    'typed.ts': [
      '/** @param {any} db */',
      'function jsdocOnly(db, value: string) { db.knex.raw("select " + value); }',
    ].join('\n'),
  });
  const js = knexLocations(runCli(directory, 'js', ['--include-contextual']).result);
  const native = knexLocations(runCli(directory, 'native', ['--include-contextual']).result);
  assert.deepEqual(native, js);
  // The duplicate `@param` block stays quiet in both engines; the other placements report.
  assert.deepEqual(js, [
    'tags.js:14',
    'tags.js:15',
    'tags.js:17',
    'tags.js:2',
    'tags.js:4',
    'tags.js:6',
    'tags.js:9',
    'typed.ts:2',
  ]);
});

// The native compiler does not carry the statement's JSDoc into `(target = function)`, so a parameter of a
// function in a parenthesised assignment counts as annotated in both engines. A plain unannotated arrow reports.
test(
  'knex member on a parameter of a function in a parenthesised assignment stays quiet in both engines',
  {
    skip: nativeSkip,
  },
  (context) => {
    const directory = makeProject(context, {
      'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, target: 'ES2022' }, files: ['assigned.js'] }),
      'assigned.js': [
        'const holder = {};',
        '/** @param {any} db */',
        'const assigned = (holder.fn = (db, value) => db.knex.raw("select " + value));',
        'const bare = (db, value) => db.knex.raw("select " + value);',
      ].join('\n'),
    });
    assert.deepEqual(knexLocations(runCli(directory, 'js', ['--include-contextual']).result), ['assigned.js:4']);
    assert.deepEqual(knexLocations(runCli(directory, 'native', ['--include-contextual']).result), ['assigned.js:4']);
  },
);

// The native compiler folds `@type` on a `this.x = value` assignment into the property's type; the JS engine
// treats the assignment declaration as annotated. Both stay quiet.
test(
  'knex member on a constructor property typed by a JSDoc tag stays quiet in both engines',
  {
    skip: nativeSkip,
  },
  (context) => {
    const directory = makeProject(context, {
      'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, target: 'ES2022' }, files: ['legacy.js'] }),
      'legacy.js': [
        'function Legacy(db) { /** @type {any} */ this.db = db; }',
        'Legacy.prototype.run = function (value) { this.db.knex.raw("select " + value); };',
      ].join('\n'),
    });
    assert.deepEqual(knexLocations(runCli(directory, 'js', ['--include-contextual']).result), []);
    assert.deepEqual(knexLocations(runCli(directory, 'native', ['--include-contextual']).result), []);
  },
);

// The adapter reads no comments, so the native tree itself must carry the JSDoc types the rules rely on.
test('the native tree folds JSDoc types into JavaScript files', { skip: nativeSkip }, (context) => {
  const directory = makeProject(context);
  const file = path.join(directory, 'folded.js');
  fs.writeFileSync(
    file,
    ['/** @param {any} db */', 'function typed(db) { return /** @type {any} */ (db); }'].join('\n'),
  );
  const kinds: string[] = [];
  let parameterType: unknown;
  const probe: SourceAnalyzer = {
    pillar: 'security',
    analyzeFile(_program, sourceFile) {
      const visit = (node: Node): void => {
        if (ts.isParameter(node)) parameterType = node.type;
        kinds.push(ts.SyntaxKind[node.kind]);
        ts.forEachChild(node, visit);
      };
      visit(sourceFile);
      return [];
    },
  };
  analyzeNative({ files: [file], fallback: true, analyzers: [probe] });
  assert.ok(parameterType, 'the parameter carries its JSDoc type');
  assert.ok(kinds.includes('AsExpression'), 'a JSDoc cast becomes an as expression');
});
