import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sourceFileNamed } from './helpers.js';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { withProgram } from '../performance/helpers.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import { analyzeFile } from '../../lib/security/analyze.js';

const ruleId = 'secret-in-log';
const scope = (statement: string) =>
  [
    'declare const logger: any; declare const user: any; declare const password: string; declare const token: string;',
    'declare const tokenId: string; declare const tokens: string[]; declare const maxTokens: number;',
    'declare const apiKey: string; declare const passwordLength: number; declare const hasPassword: boolean;',
    'declare const mask: (value: string) => string;',
    `export class Service { private readonly logger: any; run(req: any, dto: any) { ${statement} } }`,
  ].join('\n');

test('secret-named values in logger calls are reported by default', () => {
  const statements = [
    'console.log(password);',
    'console.log("login", token);',
    'this.logger.log(`Reset token ${token}`);',
    'logger.debug("body " + dto.password);',
    'logger.info({ password });',
    'logger.info({ user: user.id, apiKey: user.apiKey });',
    'logger.warn({ password: hashed });',
    'console.error("failed", { authorization: req.headers.authorization });',
    'logger.error(token || "none");',
    'this.logger.verbose(user.accessToken);',
  ];
  for (const statement of statements) {
    const source = scope(statement).replace('declare const mask', 'declare const hashed: string; declare const mask');
    assert.equal(defaultFindingsOf(ruleId, source).length, 1, statement);
  }
});

test('the message names the value', () => {
  const [finding] = findingsOf(ruleId, scope('console.log(dto.refreshToken);'));
  assert.match(finding.message, /^`refreshToken` is written to the log/);
});

test('a whole request body or header object is contextual', () => {
  for (const statement of ['console.log(req.body);', 'logger.info(JSON.stringify(req.headers));']) {
    const findings = findingsOf(ruleId, scope(statement));
    assert.equal(findings.length, 1, statement);
    assert.ok(findings[0].contextualReason, statement);
  }
});

test('metadata names, plurals, literals, masked values, numbers and other receivers are clean', () => {
  const statements = [
    'console.log(tokenId);',
    'console.log(tokens, maxTokens);',
    'logger.info({ passwordLength, hasPassword });',
    'logger.info({ tokenExpiresAt: dto.expiresAt, tokenType: "bearer" });',
    'console.log("invalid password");',
    'console.log(`token missing for ${user.id}`);',
    'console.log(mask(token));',
    'console.log(token.slice(0, 4));',
    'logger.info({ password: "***" });',
    'logger.info({ token: 12 });',
    'console.log(user.password.length);',
    'other.log(password);',
    'save(password);',
    'logger.info(dto.tokenCount);',
  ];
  for (const statement of statements) {
    const source = scope(statement).replace(
      'declare const mask',
      'declare const other: any; declare function save(v: string): void; declare const mask',
    );
    assert.equal(findingsOf(ruleId, source).length, 0, statement);
  }
});

test('a number or boolean typed value is clean even with a secret-like name', () => {
  const source = 'declare const token: number; declare const cookie: boolean;\nconsole.log(token, cookie);';
  assert.equal(findingsOf(ruleId, source).length, 0);
});

test('only a newly generated credential deliberately printed by a CLI command is skipped', () => {
  const source = [
    "import { CommandRunner } from 'nest-commander';",
    'declare const service: { generateApiKeyToken(): Promise<{ token: string }> };',
    'class KeyCommand extends CommandRunner {',
    '  private logger: any;',
    '  async run(receivedToken: { token: string }) {',
    '    const generated = await service.generateApiKeyToken();',
    '    this.logger.log(generated.token);',
    '    this.logger.error(receivedToken.token);',
    '  }',
    '}',
  ].join('\n');
  const filename = 'create-key.command.ts';
  const findings = withProgram('', { [filename]: source }, (program: ProgramAdapter) => {
    const command = sourceFileNamed(program, filename);
    return analyzeFile(program, command).filter((finding) => finding.ruleId === ruleId);
  });
  assert.deepEqual(
    findings.map(({ line }) => line),
    [8],
  );
});

test('secret-in-log inspects inline payloads inside unshadowed replacer-free JSON.stringify', () => {
  const source = [
    'declare const logger: any;',
    'export function logPayload(token: string, requestId: string, payload: { token: string }) {',
    '  logger.info(JSON.stringify({ token }));',
    '  logger.info(JSON.stringify([{ token }]));',
    "  logger.info(JSON.stringify({ token }, ['requestId']));",
    '  logger.info(JSON.stringify(payload));',
    '  logger.info(JSON.stringify({ requestId }));',
    '}',
    'export function logShadowed(token: string) {',
    '  const JSON = { stringify: (v: unknown) => String(v) };',
    '  logger.info(JSON.stringify({ token }));',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsOf(ruleId, source).map(({ line }) => line),
    [3, 4],
  );
});

test('secret-in-log skips JSON.stringify values that serialization omits or replaces', () => {
  const source = [
    'declare const logger: any;',
    'export function logOmitted(token: string) {',
    '  logger.info(JSON.stringify({ token }));',
    '  logger.info(JSON.stringify({ token: undefined }));',
    "  logger.info(JSON.stringify({ token, toJSON() { return '[REDACTED]'; } }));",
    "  logger.info(JSON.stringify({ nested: { token, toJSON: () => 'x' } }));",
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsOf(ruleId, source).map(({ line }) => line),
    [3],
  );
});

test('secret-in-log still inspects raw logger arguments that define toJSON or undefined fields', () => {
  const source = [
    'declare const logger: any;',
    'export function logRaw(token: string) {',
    "  logger.info({ token, toJSON() { return '[REDACTED]'; } });",
    '  logger.info({ token: undefined });',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsOf(ruleId, source).map(({ line }) => line),
    [3, 4],
  );
});

const loggerPackages = {
  'node_modules/pino/package.json': '{"name":"pino","types":"index.d.ts"}',
  'node_modules/pino/index.d.ts': [
    'interface LogFn { (object: object, message?: string, ...args: unknown[]): void; (message: string, ...args: unknown[]): void; }',
    'export interface BaseLogger { info: LogFn; warn: LogFn; error: LogFn; fatal: LogFn; }',
    'export type Logger = BaseLogger & { child(bindings: object, options?: object): Logger };',
    'declare function pino(options?: object): Logger;',
    'declare namespace pino { function destination(): { write(line: string): void }; }',
    'export default pino;',
  ].join('\n'),
  'node_modules/winston/package.json': '{"name":"winston","types":"index.d.ts"}',
  'node_modules/winston/index.d.ts': [
    'export interface Logger { info(message: unknown, ...meta: unknown[]): Logger; error(message: unknown, ...meta: unknown[]): Logger; }',
    'export declare function info(message: unknown, ...meta: unknown[]): Logger;',
  ].join('\n'),
  'node_modules/@types/bunyan/package.json': '{"name":"@types/bunyan","types":"index.d.ts"}',
  'node_modules/@types/bunyan/index.d.ts':
    'declare class Logger { warn(...params: unknown[]): void; child(options: object): Logger; }\nexport = Logger;',
  'node_modules/@nestjs/common/package.json': '{"name":"@nestjs/common","types":"index.d.ts"}',
  'node_modules/@nestjs/common/index.d.ts': [
    'export declare class Logger { log(message: unknown, ...rest: unknown[]): void; }',
    'export declare class Notifier { log(message: unknown): void; }',
  ].join('\n'),
};

const libraryLoggerSource = (statement: string) =>
  [
    "import pino from 'pino';",
    "import * as winston from 'winston';",
    "import Bunyan = require('bunyan');",
    "import { Logger, Notifier } from '@nestjs/common';",
    'declare const mask: (value: string) => string;',
    'const appLog = pino();',
    "const redacted = pino({ redact: ['token'] });",
    'declare const childOptions: { redact: string[] };',
    'let reassigned = pino();',
    "reassigned = pino({ redact: ['token'] });",
    'const aliased = redacted;',
    "const billing = redacted.child({ service: 'billing' });",
    "const plainChild = appLog.child({ service: 'billing' });",
    'export class Service {',
    "  private readonly scrubbed = pino({ redact: ['token'] });",
    '  constructor(private readonly audit: winston.Logger, private readonly trail: Bunyan, private readonly events: Logger, private readonly notifier: Notifier) {}',
    `  run(apiKey: string, password: string, token: string, passwordLength: number) { ${statement} }`,
    '}',
  ].join('\n');

test('secret-in-log recognises pino, winston, bunyan and Nest loggers by their declarations', () => {
  const reported = [
    'appLog.info({ apiKey });',
    'appLog.child({ token });',
    'plainChild.child({ token });',
    "appLog.child({ service: 'billing' }).child({ token });",
    'this.audit.error({ token });',
    'winston.info(password);',
    'this.trail.warn({ password });',
    'this.trail.child({ token });',
    'this.events.log(token);',
  ];
  for (const statement of reported)
    assert.equal(defaultFindingsOf(ruleId, libraryLoggerSource(statement), loggerPackages).length, 1, statement);
  const clean = [
    'appLog.info({ apiKey: mask(apiKey) });',
    "appLog.child({ token }, { redact: ['token'] });",
    'appLog.child({ token }, childOptions);',
    'winston.info(mask(password));',
    'this.trail.warn({ passwordLength });',
    'this.notifier.log(token);',
    'redacted.child({ token });',
    'reassigned.child({ token });',
    'aliased.child({ token });',
    'billing.child({ token });',
    "redacted.child({ service: 'billing' }).child({ token });",
    "pino({ redact: ['token'] }).child({ token });",
    "pino({ ['re' + 'dact']: ['token'] }).child({ token });",
    'this.scrubbed.child({ token });',
  ];
  for (const statement of clean)
    assert.equal(findingsOf(ruleId, libraryLoggerSource(statement), loggerPackages).length, 0, statement);
});

const childSource = (statement: string) =>
  [
    "import pino from 'pino';",
    "import Bunyan = require('bunyan');",
    'declare const opts: object;',
    'declare const ctx: { token: string };',
    'const appLog = pino();',
    "const paths = ['password'];",
    "const tokenRedacted = pino({ redact: ['token'] });",
    "const otherRedacted = pino({ redact: { paths: ['password', 'auth.secret'], censor: '***' } });",
    'const otherByName = pino({ redact: paths });',
    "const wildcard = pino({ redact: ['user.*'] });",
    'const opaqueRedact = pino({ redact: opts });',
    'const unsetRedact = pino({ redact: undefined });',
    "const bunyanLog = new Bunyan({ name: 'app', redact: ['token'] } as never);",
    'export class Service {',
    '  constructor(private readonly trail: Bunyan) {}',
    `  run(token: string, password: string) { const bindings = { token }; const nested = { ...bindings }; ${statement} }`,
    '}',
  ].join('\n');

test('secret-in-log reads child bindings through aliases, spreads and readable options', () => {
  const reported = [
    'appLog.child(bindings);',
    'appLog.child({ ...bindings });',
    'appLog.child(nested);',
    "appLog.child({ token }, { level: 'debug' });",
    'appLog.child({ token }, { redact: undefined });',
    'otherRedacted.child({ token });',
    'otherByName.child({ token });',
    'unsetRedact.child({ token });',
    'bunyanLog.child({ token });',
    'this.trail.child({ token }, true);',
  ];
  for (const statement of reported)
    assert.equal(defaultFindingsOf(ruleId, childSource(statement), loggerPackages).length, 1, statement);
  const clean = [
    'tokenRedacted.child(bindings);',
    'tokenRedacted.child({ token });',
    "appLog.child({ token }, { redact: ['token'] });",
    'appLog.child({ token }, opts);',
    'otherRedacted.child({ auth: { secret: token } });',
    'otherRedacted.child({ password });',
    'wildcard.child({ user: { token } });',
    'opaqueRedact.child({ token });',
    'appLog.child({ ...ctx });',
  ];
  for (const statement of clean)
    assert.equal(findingsOf(ruleId, childSource(statement), loggerPackages).length, 0, statement);
});

test('secret-in-log ignores child bindings overwritten by a later property', () => {
  const source = libraryLoggerSource("const fields = { token }; appLog.child({ ...fields, token: '[redacted]' });");
  assert.equal(findingsOf(ruleId, source, loggerPackages).length, 0);
  const computed = libraryLoggerSource("const field = 'token'; appLog.child({ token, [field]: '[redacted]' });");
  assert.equal(findingsOf(ruleId, computed, loggerPackages).length, 0);
  const spread = libraryLoggerSource(
    'declare const overrides: Record<string, unknown>; appLog.child({ token, ...overrides });',
  );
  assert.equal(findingsOf(ruleId, spread, loggerPackages).length, 1);
});

test('secret-in-log reports an aliased child binding at the reference in the call', () => {
  const source = childSource('appLog.child(bindings);');
  const [finding] = defaultFindingsOf(ruleId, source, loggerPackages);
  const line = source.split('\n').findIndex((text) => text.includes('appLog.child(bindings)')) + 1;
  assert.equal(finding.line, line);
  assert.equal(finding.column, source.split('\n')[line - 1].indexOf('bindings);') + 1);
});

test('secret-in-log uses complete paths for Pino child bindings', () => {
  const quotedPath = JSON.stringify('["settings\\"label"]');
  const cases = [
    ["pino({ redact: ['auth.token'] }).child({ token });", 1],
    ["pino({ redact: ['token'] }).child({ auth: { token } });", 1],
    ["pino({ redact: ['auth'] }).child({ auth: { token } });", 0],
    ["pino({ redact: ['user.*'] }).child({ auth: { token } });", 1],
    ["pino({ redact: ['user.*'] }).child({ user: { token } });", 0],
    ["pino({ redact: ['token'] }).child({ auth: { ...bindings } });", 1],
    ["pino({ redact: ['auth.token'] }).child({ auth: { ...bindings } });", 0],
    [`pino({ redact: ['["a.b"].token'] }).child({ 'a.b': { token } });`, 0],
    [`pino({ redact: ['a.b.token'] }).child({ 'a.b': { token } });`, 1],
    ["pino({ redact: ['users[*].token'] }).child({ users: [{ token }] });", 0],
    ["declare const field: string; pino({ redact: ['other'] }).child({ [field]: token });", 1],
    ["declare const field: string; pino({ redact: ['*'] }).child({ [field]: token });", 0],
    ['const entries = [{ token }]; appLog.child({ entries: [...entries] });', 1],
    ["const entries = [{ token }]; pino({ redact: ['entries'] }).child({ entries: [...entries] });", 0],
    ["const entries = [{ token }]; pino({ redact: ['entries[*].token'] }).child({ entries: [...entries] });", 0],
    ["const entries = [{ token }]; pino({ redact: ['[0].token'] }).child({ entries: [...entries] });", 1],
    ['appLog.child({ get metadata() { return { token }; } });', 1],
    [`pino({ redact: [${quotedPath}] }).child({ token });`, 1],
  ] as const;
  for (const [statement, count] of cases)
    assert.equal(defaultFindingsOf(ruleId, childSource(statement), loggerPackages).length, count, statement);
});

test('secret-in-log checks each readable Pino option branch and honors child overrides', () => {
  const cases = [
    ["const branch = Math.random() > 0.5 ? pino({ redact: ['token'] }) : pino(); branch.child({ token });", 1],
    [
      "const branch = Math.random() > 0.5 ? pino({ redact: ['token'] }) : pino({ redact: ['*'] }); branch.child({ token });",
      0,
    ],
    ["tokenRedacted.child({ token }, { redact: ['password'] });", 1],
    ['tokenRedacted.child({}, { redact: [] }).child({ token });', 1],
    ['tokenRedacted.child({ token }, { redact: undefined });', 0],
    ["const plainOptions = { level: 'info' }; appLog.child({ token }, plainOptions);", 1],
    ["const parentOptions = { redact: ['token'] }; pino(parentOptions).child({ token });", 0],
    ["const parentOptions = { level: 'info' }; pino({ ...parentOptions }).child({ token });", 1],
    [
      "const parentOptions = { level: 'info' }; const label = typeof parentOptions; pino(parentOptions).child({ token });",
      1,
    ],
    ["const parentOptions = { redact: ['token'] }; pino({ ...parentOptions }).child({ token });", 0],
    // A computed key held in a readable const still names the redact option.
    ["const key = 'redact'; pino({ [key]: { paths: ['other'] } }).child({ token });", 1],
    ["const key = 'redact'; pino({ [key]: ['token'] }).child({ token });", 0],
    ["const settings = { redact: ['elsewhere'] }; settings.redact = ['token']; pino(settings).child({ token });", 0],
    ['pino({ redact: { paths } }).child({ token });', 1],
    ['pino({ redact: { paths } }).child({ password });', 0],
    ['pino({ redact: [...paths] }).child({ token });', 1],
    ['pino({ redact: [...paths] }).child({ password });', 0],
    ["const path = 'password'; pino({ redact: [path] }).child({ token });", 1],
    ["const path = 'token'; const alias = path; pino({ redact: [alias] }).child({ token });", 0],
    ['pino(pino.destination()).child({ token });', 1],
    [
      "const pathsToKeep = ['token']; const pathsAlias = pathsToKeep; pino({ redact: { paths: pathsAlias } }).child({ token });",
      0,
    ],
    ["pino({ redact: { paths: ['token'], censor: (value) => value } }).child({ token });", 1],
    ["pino({ redact: { paths: ['token'], censor: () => '[REDACTED]' } }).child({ token });", 0],
    ['pino().info(password);', 1],
    ['pino().child(password);', 1],
    ['const stream = { write(line: string) {} }; pino(stream).child({ token });', 1],
    ["const { log = pino() } = { log: pino({ redact: ['token'] }) }; log.child({ token });", 0],
    ["const { log = pino({ redact: ['token'] }) } = { log: undefined }; log.child({ token });", 0],
    ['const { log = pino() } = { log: undefined }; log.child({ token });', 1],
    [
      "const undefined = (v: unknown) => v; pino({ redact: { paths: ['token'], censor: undefined } }).child({ token });",
      1,
    ],
    [
      "const undefined = '[visible]'; pino({ redact: { paths: ['token'], censor: () => undefined } }).child({ token });",
      1,
    ],
    ["declare const key: string; appLog.child({ token, [key]: 'safe' });", 1],
  ] as const;
  for (const [statement, count] of cases)
    assert.equal(defaultFindingsOf(ruleId, childSource(statement), loggerPackages).length, count, statement);
});
