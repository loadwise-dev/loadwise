import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintBothWays } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import type { Finding, ProgramAdapter } from '../../lib/shared/types.js';
import type { FileMap } from '../types/project-files.js';
import { findSourceFile } from '../types/source-files.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { providerTokenEvidence } from '../../lib/shared/review-first-rules.js';
import { generatedPrivateKeys } from './generated-keys.js';
import { tempProject } from '../shared/temp-project.js';
import { defaultFindingsOf, visibleFindingsOf } from './exposure-helpers.js';
import type { LocatedFinding } from '../types/security.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

// Fixture URLs are assembled at run time so this file holds no credential URI that a secret scanner matches.
const userInfo = (user: string, password: string) => [user, password].join(':');

// Confirmation depends on the file's path from its repository root, so these scans run on a project outside this
// repository, whose test folder would make every fixture a sample.
function scannedSecretFindings(context: TestContext, files: Record<string, string>, file: string): Finding[] {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['**/*.ts'] }),
    ...files,
  });
  const result = spawnSync(process.execPath, [cli, 'sec', '--json', '--include-contextual'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  return findings.filter((finding) => finding.ruleId === 'hardcoded-secret' && finding.file === file);
}

function secretFindings(source: string, files: FileMap = {}) {
  return lint(source, files).filter((finding: Finding) => finding.ruleId === 'hardcoded-secret');
}

const stripeKey = 'sk_live_' + 'q7Zr3KvX9mBw2LdT5nYc8HfJ';
const awsKey = 'AKIA' + 'Q7ZR3KVX2MBW5LDT';
const githubToken = 'ghp_' + 'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIy';
const slackToken = 'xoxb-' + '839204716253-q7Zr3KvX9mBw';
const privateKeyBody = 'MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj';

test('known credential shapes are reported in strings and templates', () => {
  const source = [
    `export const stripe = '${stripeKey}';`,
    `export const aws = { accessKeyId: '${awsKey}' };`,
    `export const github = \`${githubToken}\`;`,
    `export const slack = ['${slackToken}'];`,
    `export const pem = '-----BEGIN RSA PRIVATE KEY-----\\n${privateKeyBody}\\n-----END RSA PRIVATE KEY-----';`,
    `export const header = { Authorization: \`Bearer ${githubToken}\` };`,
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  assert.deepEqual(
    typed
      .filter((finding: Finding) => finding.ruleId === 'hardcoded-secret')
      .map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]),
    [1, 2, 3, 4, 5, 6].map((line) => [line, false]),
  );
  assert.equal(untyped.filter((finding: Finding) => finding.ruleId === 'hardcoded-secret').length, 6);
});

test('provider tokens and complete keys are confirmed; truncated keys, placeholders and named values are not', (context) => {
  const { rsaPkcs8, ed25519 } = generatedPrivateKeys();
  const source = [
    `export const stripe = '${stripeKey}';`,
    `export const pem = '-----BEGIN RSA PRIVATE KEY-----\\n${privateKeyBody}\\n-----END RSA PRIVATE KEY-----';`,
    "export const config = { jwtSecret: 'Xk9$mP2vQ7wLz4Rt' };",
    `export const rsa = ${JSON.stringify(rsaPkcs8)};`,
    `export const ed = ${JSON.stringify(ed25519)};`,
    `export const privateKeyDataHolder = ${JSON.stringify(rsaPkcs8)};`,
    `export const certificate = { samplePrivateKey: ${JSON.stringify(ed25519)} };`,
  ].join('\n');
  const findings = scannedSecretFindings(context, { 'main.ts': source }, 'main.ts');
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.confidence]),
    [
      [1, 'confirmed'],
      [2, undefined],
      [3, undefined],
      [4, 'confirmed'],
      [5, 'confirmed'],
      [6, undefined],
      [7, undefined],
    ],
  );
  assert.equal(findings[0].confidenceReason, providerTokenEvidence);
  assert.match(findings[3].confidenceReason ?? '', /complete key/);
});

test('the final visibility policy hides unconfirmed findings that carry no contextual reason', () => {
  // The virtual program lives under the repository's test/ folder, a sample path, so nothing here is confirmed.
  const source = [
    `export const stripe = '${stripeKey}';`,
    "export const config = { jwtSecret: 'Xk9$mP2vQ7wLz4Rt' };",
  ].join('\n');
  const lines = (findings: LocatedFinding[]) => findings.map((finding) => finding.line);
  assert.deepEqual(lines(defaultFindingsOf('hardcoded-secret', source)), [1, 2]);
  assert.deepEqual(lines(visibleFindingsOf('hardcoded-secret', source)), []);
});

test('a provider token in an example, demo or fixture file is reported but not confirmed', (context) => {
  const source = `export const stripe = '${stripeKey}';`;
  const filenames = ['examples/client.ts', 'demo/app.ts', 'src/client.example.ts', 'fixtures/keys.ts', 'src/client.ts'];
  const confidences = filenames.map((filename) => {
    const findings = scannedSecretFindings(context, { [filename]: source }, filename);
    assert.equal(findings.length, 1, filename);
    return findings[0].confidence;
  });
  assert.deepEqual(confidences, [undefined, undefined, undefined, undefined, 'confirmed']);
});

test('known credential shapes are not reported for placeholders, short values and prose', () => {
  const findings = secretFindings(
    [
      "export const a = 'sk_live_xxxxxxxxxxxxxxxxxxxxxxxx';",
      "export const b = 'AKIAIOSFODNN7EXAMPLE';",
      "export const c = 'Set STRIPE_KEY to sk_live_<your key>';",
      "export const d = 'ghp_short';",
      "export const e = '-----BEGIN PRIVATE KEY-----';",
      "export const f = pem.replace('-----BEGIN RSA PRIVATE KEY-----', '');",
      "export const g = 'my_sk_live_ish';",
      "export const h = 'npm_config_registry';",
    ].join('\n'),
  );
  assert.deepEqual(findings, []);
});

test('generated-looking passwords in connection URLs are reported; defaults and placeholders are not', () => {
  const findings = secretFindings(
    [
      "export const a = 'postgres://" + userInfo('admin', 'Tr0ub4dor-8cZx') + "@db.internal:5432/app';",
      "export const b = 'mongodb+srv://" + userInfo('svc', 'Qm7%21vX2pLk9z') + "@cluster0.mongodb.net/shop';",
      "export const c = 'postgres://" + userInfo('user', 'password') + "@localhost:5432/app';",
      "export const d = 'postgres://" + userInfo('postgres', 'postgres') + "@localhost/app';",
      "export const e = 'mysql://" + userInfo('root', '<password>') + "@db/app';",
      "export const f = 'redis://" + userInfo('', 'changeme123') + "@cache:6379';",
      "export const g = 'https://user@example.com/path';",
      "export const h = 'amqp://" + userInfo('guest', 'guest') + "@rabbit:5672';",
      "export const i = 'postgres://" + userInfo('app', 'abc12345') + "@db/app';",
      "export const j = 'postgres://" + userInfo('app', '{{Db_Pass-2024}}') + "@db/app';",
      "export const k = 'postgres://" + userInfo('app', '$(Db_Pass_9x)') + "@db/app';",
      "export const l = 'postgres://" + userInfo('app', '%Xz_Pq7w-9k%') + "@db/app';",
      "export const m = 'postgres://" + userInfo('app', '__Db7Pq-w9kRx__') + "@db/app';",
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.contextualReason]),
    [
      [1, undefined],
      [2, undefined],
    ],
  );
});

test('a generated-looking URL password in a template with an interpolated host is reported', () => {
  const findings = secretFindings(
    [
      'declare const dbHost: string; declare const dbPassword: string;',
      'export const a = `postgres://' + userInfo('admin', 'Tr0ub4dor-8cZx') + '@${dbHost}/app`;',
      'export const b = `postgres://' + userInfo('postgres', 'postgres') + '@${dbHost}/app`;',
      'export const c = `postgres://admin:${dbPassword}@${dbHost}/app`;',
      'export const d = `postgres://${dbHost}:5432/app`;',
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    [2],
  );
});

test('an Adonis environment validation snippet is contextual only at the code generator', () => {
  const source = [
    'declare const kind: "secret"; declare const name: string;',
    'class EnvCommand {',
    '  declare createCodemods: () => Promise<{ defineEnvValidations(value: unknown): Promise<void> }>;',
    '  async run() {',
    '    const codemods = await this.createCodemods();',
    '    const validation = { secret: "Env.schema.secret()" }[kind];',
    '    await codemods.defineEnvValidations({ variables: { [name]: validation } });',
    '  }',
    '}',
    'export const jwtSecret = "Env.schema.secret()";',
  ].join('\n');
  const findings = secretFindings(source);
  assert.match(findings[0].message, /schema generator/);
  const leaked = source.replace(
    'variables: { [name]: validation } });',
    'variables: { [name]: validation } });\n    console.log(validation);',
  );
  assert.equal(secretFindings(leaked)[0].contextualReason, undefined);
  assert.equal(secretFindings(leaked.replace('log(validation)', 'log({ validation })'))[0].contextualReason, undefined);
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [6, true],
      [10, false],
    ],
  );
});

test('PostHog and modern PyPI credential shapes omit placeholders and public identifiers', () => {
  // Deterministic nonfunctional fixture values. Neither came from a provider.
  const base57Fixture = 'A2c4D6e8F3g5H7j9K2m4N6p8Q3r5S7t9U2v4W6x8Y3z5B7d9';
  const posthog = 'phx_' + base57Fixture;
  const pypi =
    'pypi-AgEIcHlwaS5vcmc' + Buffer.from('synthetic PyPI signature for scanner tests only!').toString('base64url');
  const findings = secretFindings(
    [
      `export const personal = '${posthog}';`,
      `export const publish = '${pypi}';`,
      `export const publicId = 'phc_${base57Fixture}';`,
      `export const placeholder = 'phx_${'A'.repeat(48)}';`,
      "export const instruction = 'Paste the pypi- prefix here';",
      `export const diagnostic = 'Update your publishing setup with ${pypi}';`,
      `export const combined = 'phc_${base57Fixture} is paired with ${posthog}';`,
      `export const replacement = 'phx_${'changeme'.repeat(6)}';`,
      `export const masked = 'phs_${'redacted'.repeat(6)}';`,
      `export const cyclic = 'phx_${'abcdef'.repeat(8)}';`,
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [1, 2, 6, 7],
  );
  const report = JSON.stringify(findings);
  assert.ok(!report.includes(posthog) && !report.includes(pypi));
});

test('session secrets support shorthand and rotated keys', () => {
  const source = [
    "import session from 'express-session';",
    "const secret = 'keyboard cat session';",
    'session({ secret });',
    "session({ secret: [process.env.KEY, 'keyboard cat retired'] });",
  ].join('\n');
  assert.deepEqual(
    secretFindings(source).map((finding: Finding) => finding.line),
    [2, 4],
  );
});

test('signing keys written as string literals are reported', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    "import session from 'express-session';",
    "import { createHmac } from 'node:crypto';",
    "const SIGNING = 'a-long-hmac-signing-value';",
    'export function sign(payload: object, body: string) {',
    "  jwt.sign(payload, 'hunter2-signing-key');",
    "  jwt.verify('token', process.env.JWT_SECRET || 'fallback-signing-key');",
    "  createHmac('sha256', SIGNING).update(body);",
    "  session({ secret: 'keyboard cat session' });",
    '}',
  ].join('\n');
  // Line 6 is a weak JWT key, which `jwt-weak-secret-literal` reports instead.
  assert.deepEqual(
    secretFindings(source).map((finding: Finding) => finding.line),
    [4, 7, 9],
  );
});

test('a weak JWT key gets one jwt-weak-secret-literal finding, and other signing keys stay hardcoded-secret', () => {
  const source = [
    "import jwt from 'jsonwebtoken';",
    "import { createHmac } from 'node:crypto';",
    'export function sign(payload: object, body: string) {',
    "  jwt.sign(payload, 'secret');",
    "  jwt.sign(payload, 'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU');",
    "  createHmac('sha256', 'hunter2-signing-key').update(body);",
    '}',
  ].join('\n');
  const findings = lint(source).filter(
    (finding: Finding) => finding.ruleId === 'hardcoded-secret' || finding.ruleId === 'jwt-weak-secret-literal',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.ruleId, finding.line]),
    [
      ['jwt-weak-secret-literal', 4],
      ['hardcoded-secret', 5],
      ['hardcoded-secret', 6],
    ],
  );
});

test('a weak JWT key stays hardcoded-secret when jwt-weak-secret-literal is off for the file', () => {
  const source = ["import jwt from 'jsonwebtoken';", "export const token = jwt.sign({ sub: 1 }, 'secret');"].join('\n');
  const jwtRuleOff = { isRuleEnabled: (ruleId: string) => ruleId !== 'jwt-weak-secret-literal' };
  assert.deepEqual(
    lint(source, {}, jwtRuleOff)
      .filter((finding: Finding) => finding.ruleId === 'hardcoded-secret')
      .map((finding: Finding) => finding.line),
    [2],
  );
  assert.deepEqual(secretFindings(source), []);
});

test('signing keys read from the environment or a variable are not reported', () => {
  const findings = secretFindings(
    [
      "import jwt from 'jsonwebtoken';",
      "import { createHmac } from 'node:crypto';",
      'export function sign(payload: object, key: string) {',
      '  jwt.sign(payload, key);',
      '  jwt.sign(payload, process.env.JWT_SECRET!);',
      "  jwt.sign(payload, '<your-secret-here>');",
      "  jwt.sign(payload, 'JWT_SECRET');",
      "  createHmac('sha256', key).update('body');",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(findings, []);
});

test('named values are default when high-entropy and contextual when low-entropy', () => {
  const source = [
    "export const config = { jwtSecret: 'Xk9$mP2vQ7wLz4Rt', clientSecret: 'cookingschool2024' };",
    "const apiKey = process.env.API_KEY ?? 'Ab3dEf6hIj9kLm2nOp5q';",
    "export class Settings { privateKey = 'aB1!cD2@eF3#gH4$'; }",
    "export function connect(password = 'Pr0d-Passw0rd!x') { return password; }",
    "export const db = { password: 'c1d2e3f4a5b6c7d8e9f0' };",
  ].join('\n');
  const findings = secretFindings(source);
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]),
    [
      [1, false],
      [1, true],
      [2, false],
      [3, false],
      [4, false],
      [5, true],
    ],
  );
});

// Findings of the secret rule for a file other than main.ts in the virtual project.
function secretFindingsIn(filename: string, source: string) {
  return withProgram('export {};', { [filename]: source }, (program: ProgramAdapter) => {
    const sourceFile = findSourceFile(program, (file) => file.fileName.endsWith(filename));
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === 'hardcoded-secret');
  });
}

test('test, fixture and documentation sources do not report named values', () => {
  const named = "export const user = { password: 'Xk9$mP2vQ7wLz4Rt', jwtSecret: 'aB1!cD2@eF3#gH4$' };";
  assert.equal(secretFindingsIn('src/users.ts', named).length, 2);
  for (const filename of ['fixtures/users.ts', 'src/users.spec.ts', 'src/swagger-example.ts'])
    assert.deepEqual(secretFindingsIn(filename, named), [], filename);
});

test('known credential shapes in test sources are contextual', () => {
  const [finding] = secretFindingsIn('src/billing.spec.ts', `export const key = '${stripeKey}';`);
  assert.equal(finding.contextualReason, 'Test or example source.');
});

// Realistic values that look like credentials to a pattern matcher and are not.
const notSecrets = [
  ["export const a = { password: 'password' };"],
  ["export const a = { password: 'changeme' };"],
  ["export const a = { password: '' };"],
  ["export const a = { password: 'your-password-here' };"],
  ["export const a = { password: '<password>' };"],
  ["export const a = { password: '********' };"],
  ["export const a = { password: 'xxxxxxxxxxxxxxxxxx' };"],
  ["export const a = { password: 'example-password-123' };"],
  ["export const a = { password: 'Please enter your password' };"],
  ["export const a = { secret: 'client-secret' };"],
  ["export const a = { secret: 'JWT_SECRET' };"],
  ["export const a = { secret: 'dummy-secret-value-for-docs' };"],
  ["export const a = { apiKey: 'x-api-key' };"],
  ["export const a = { apiKey: 'X_API_KEY' };"],
  ['export const a = { apiKey: process.env.API_KEY };'],
  ["export const a = { accessToken: 'auth/invalid_access_token' };"],
  ["export const INVALID_ACCESS_TOKEN = 'auth/invalid_access_token';"],
  ["export const FORGOT_PASSWORD = 'forgot-password';"],
  ["export const PASSWORD_RESET_TEMPLATE = 'password-reset-template';"],
  ["export const a = { passwordField: 'password' };"],
  ["export const passwordPattern = '^(?=.*[A-Z])(?=.*[0-9]).{8,}$';"],
  ["export const passwordMessage = 'Password must contain 8 characters';"],
  ["export const passwordUrl = 'https://example.com/reset-password-page';"],
  ["export const secretPath = '/var/run/secrets/kubernetes.io/token';"],
  ["export const authToken = 'Bearer';"],
  ["export const a = { authToken: 'Bearer abc.def.ghi' };"],
  ["export const clientSecret = 'secret';"],
  ["export const encryptionKey = 'encryption-key';"],
  ["export const jwtSecret = 'jwt-secret';"],
  ["export const privateKey = 'private-key-file-name';"],
  ["export const a = { password: 'test-password-for-ci' };"],
  ["export const a = { password: 'dev-password-local' };"],
  ["export const a = { secret: 'default-secret-value' };"],
  ["export const a = { secret: 'my-super-secret-key' };"],
  ["export const a = { secret: 'replace-me-with-a-real-secret' };"],
  ["export const a = { password: 'todo-set-a-password' };"],
  ["export const secret = ['a', 'b'].join('-');"],
  ['export const secret = `${prefix}-secret-key-value`;\ndeclare const prefix: string;'],
  ["export const apiKey = 'abc';"],
  ["export const a = { password: 'short1!' };"],
  ["export const a = { secret: 'aaaaaaaaaaaaaaaaaaaa' };"],
  ["export const a = { secret: '12345678901234567890' };"],
  ["export const a = { secret: 'http://localhost:3000/secret' };"],
  ["export const a = { secret: './config/secret.pem' };"],
  ["export const a = { name: 'Xk9$mP2vQ7wLz4Rt' };"],
  ["export const a = { token: 'Xk9$mP2vQ7wLz4Rt' };"],
  ['export const a = { passwordHash: bcryptHash };\ndeclare const bcryptHash: string;'],
  [
    "@ApiBody({ examples: { ok: { value: { password: 'StrongPass123!' } } } })\nexport class Dto {}\ndeclare function ApiBody(options: object): ClassDecorator;",
  ],
  ["export const REGISTRATION_EXAMPLE = { password: 'SecurePass1!' };"],
  ["export const EXAMPLE_ACCESS_TOKEN = 'eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc123def456';"],
  ["import jwt from 'jsonwebtoken';\nexport const t = (k: string) => jwt.sign({}, k);"],
];

test('a table of realistic non-secrets is never reported', () => {
  assert.ok(notSecrets.length >= 40);
  for (const [source] of notSecrets) assert.deepEqual(secretFindings(source), [], source);
});

test('runtime config and env fallbacks with placeholder words are reported while sample files stay quiet', () => {
  const runtimeConfig = withProgram(
    'export {};',
    { 'config/env/all.js': "module.exports = { cookieSecret: 'test_secret_123' };" },
    (program: ProgramAdapter) => {
      const sf = findSourceFile(program, (file) => file.fileName.endsWith('config/env/all.js'));
      return analyzeFile(program, sf).filter((finding) => finding.ruleId === 'hardcoded-secret');
    },
  );
  assert.deepEqual(
    runtimeConfig.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [{ ruleId: 'hardcoded-secret', line: 1, column: 34 }],
  );

  const envFallback = secretFindings(
    "export const s = { cookieSecret: process.env.COOKIE_SECRET || 'test_secret_123' };",
  );
  assert.deepEqual(
    envFallback.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [{ ruleId: 'hardcoded-secret', line: 1, column: 63 }],
  );

  const quotedProcessEnv = secretFindings(
    "export const s = { cookieSecret: 'process.env.COOKIE_SECRET' || 'test_secret_123' };",
  );
  assert.deepEqual(quotedProcessEnv, []);

  const concatenatedEnv = secretFindings(
    "export const s = { apiKey: ('Bearer ' + process.env.API_KEY) || 'test_secret_123' };",
  );
  assert.deepEqual(concatenatedEnv, []);

  const unreachableFallback = secretFindings(
    "export const s = { apiKey: (process.env.API_KEY || 'configured') || 'test_secret_123' };",
  );
  assert.deepEqual(unreachableFallback, []);

  const reachableFallback = secretFindings(
    "export const s = { apiKey: (process.env.API_KEY || '') || 'test_secret_123' };",
  );
  assert.deepEqual(
    reachableFallback.map(({ ruleId }) => ruleId),
    ['hardcoded-secret'],
  );

  const envOnly = secretFindings('export const s = { cookieSecret: process.env.COOKIE_SECRET };');
  assert.deepEqual(envOnly, []);

  const sampleFile = withProgram(
    'export {};',
    { 'config/env/example.js': "module.exports = { cookieSecret: 'test_secret_123' };" },
    (program: ProgramAdapter) => {
      const sf = findSourceFile(program, (file) => file.fileName.endsWith('config/env/example.js'));
      return analyzeFile(program, sf).filter((finding) => finding.ruleId === 'hardcoded-secret');
    },
  );
  assert.deepEqual(sampleFile, []);
});

test('an unfilled "..._here" secret in a runtime config file is reported; elsewhere and for other words it is not', () => {
  const configFindings = (source: string) =>
    withProgram('export {};', { 'config/env/all.js': source }, (program: ProgramAdapter) => {
      const sf = findSourceFile(program, (file) => file.fileName.endsWith('config/env/all.js'));
      return analyzeFile(program, sf).filter((finding) => finding.ruleId === 'hardcoded-secret');
    });
  const unfilled = configFindings('module.exports = { cookieSecret: "session_cookie_secret_key_here" };');
  assert.deepEqual(
    unfilled.map(({ line, contextualReason }) => [line, contextualReason]),
    [[1, undefined]],
  );
  assert.deepEqual(configFindings("module.exports = { tokenKey: 'access_token', authSecret: 'session_store' };"), []);
  assert.deepEqual(secretFindings("export const s = { cookieSecret: 'session_cookie_secret_key_here' };"), []);
});

test('self-labelled test placeholders are quiet, random values in the same position still report', () => {
  // Names must end in a recognised secret suffix, or the placeholder guard is never reached.
  const placeholders = [
    "const env = { NODE_ENV: 'test', FILE_SIGNING_SECRET: process.env.FILE_SIGNING_SECRET ?? 'ci-test-file-signing-secret-32-chars-min' };",
    "const SMOKE_ENV = { FILE_SIGNING_SECRET: 'ci-test-file-signing-secret-32-chars-min', DB_PASSWORD: 'ci' };",
  ].join('\n');
  assert.deepEqual(secretFindings(placeholders), []);
  for (const randomValue of ['Ab3dEf6hIj9kLm2nOp5q', 'ci-test-9f8aB3dEf6hIj9kLm2nOp5q']) {
    const findings = secretFindings(
      `const env = { FILE_SIGNING_SECRET: process.env.FILE_SIGNING_SECRET ?? '${randomValue}' };`,
    );
    assert.deepEqual(
      findings.map(({ ruleId, line }) => ({ ruleId, line })),
      [{ ruleId: 'hardcoded-secret', line: 1 }],
    );
  }
});
